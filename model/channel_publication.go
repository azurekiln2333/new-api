package model

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Channel mutations publish their routing effect directly instead of rebuilding
// the whole channel table. One transaction covers the channel row, its ability
// rows, its allocation rows and its audit obligation, so a committed write is
// always fully visible locally and can never lose its audit event.
//
// Publication coordinates the three derived indexes the full reload owns:
// routing (group2model2channels), the channel map (channelsIDM) with its
// advanced-custom configs, and the user-bound channel index. A full reload that
// began reading before a targeted publication must never publish over it, so
// both take channelSyncLock and compare one shared generation counter.

// channelCacheGenerationLock guards channelCacheGeneration.
var channelCacheGenerationLock sync.Mutex

// channelCacheGeneration advances on every successful routing publication.
var channelCacheGeneration int64

// channelPublicationLock keeps management commits and their local publications
// in the same order, including priority-only writes across several channels.
// Take it before polling/row locks; readers continue using channelSyncLock.
var channelPublicationLock sync.Mutex

// BumpChannelCacheGeneration marks that a targeted publication changed the
// channel routing snapshot.
func BumpChannelCacheGeneration() {
	channelCacheGenerationLock.Lock()
	channelCacheGeneration++
	channelCacheGenerationLock.Unlock()
}

// ChannelCacheGeneration reports the current routing generation.
func ChannelCacheGeneration() int64 {
	channelCacheGenerationLock.Lock()
	defer channelCacheGenerationLock.Unlock()
	return channelCacheGeneration
}

// buildUserBoundChannelIndex derives the bound-user index without publishing it,
// so a caller can decide whether to publish before mutating shared state.
func buildUserBoundChannelIndex(channels []*Channel) map[int][]int {
	index := make(map[int][]int)
	for _, channel := range channels {
		if !channel.ChannelInfo.IsMultiKey {
			continue
		}
		bound := make(map[int]struct{}, len(channel.ChannelInfo.MultiKeyUsers))
		for _, userId := range channel.ChannelInfo.MultiKeyUsers {
			if userId <= 0 {
				continue
			}
			if _, duplicate := bound[userId]; duplicate {
				continue
			}
			bound[userId] = struct{}{}
			index[userId] = append(index[userId], channel.Id)
		}
	}
	for _, ids := range index {
		slices.Sort(ids)
	}
	return index
}

// publishUserBoundChannelIndex installs a complete index. The caller holds
// channelSyncLock, so an older snapshot cannot interleave a newer publication.
func publishUserBoundChannelIndex(index map[int][]int) {
	userBoundChannelsLock.Lock()
	userBoundChannels = index
	userBoundChannelsLock.Unlock()
}

// loadChannelRoutingSnapshot reads one channel with its allocations projected on
// the caller's transaction, so the published row is the committed row rather than
// a post-commit re-read that could fail or race.
func loadChannelRoutingSnapshot(tx *gorm.DB, channelID int) (*Channel, error) {
	// The projection is a plain allocation scan; discard its logger so it cannot
	// leak credential values through a slow-query trace. The batched marker makes
	// AfterFind defer to the explicit projection below instead of running its own
	// per-row read, which would otherwise fetch the same allocations twice.
	ctx := WithBatchedChannelKeyEntries(context.Background())
	scope := tx.Session(&gorm.Session{Logger: logger.Discard, Context: ctx})
	var channel Channel
	if err := scope.Where("id = ?", channelID).First(&channel).Error; err != nil {
		return nil, err
	}
	if err := ProjectChannelKeyEntries(scope, ctx, []*Channel{&channel}, false); err != nil {
		return nil, err
	}
	return &channel, nil
}

// publishChannelLocked installs one channel's routing, channel-map entry and
// derived config from an already projected row. The caller holds channelSyncLock.
func publishChannelLocked(channel *Channel) {
	if channelsIDM == nil {
		channelsIDM = make(map[int]*Channel)
	}
	if group2model2channels == nil {
		group2model2channels = make(map[string]map[string][]int)
	}
	if channel2advancedCustomConfig == nil {
		channel2advancedCustomConfig = make(map[int]*kitdto.AdvancedCustomConfig)
	}
	if channel.ChannelInfo.IsMultiKey {
		channel.Keys = channel.GetKeys()
		// A full reload preserves the live polling cursor when the stored row is
		// still a polling multi-key channel; a targeted publication must not
		// silently reset a cursor the router is actively advancing.
		if channel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
			if previous, ok := channelsIDM[channel.Id]; ok &&
				previous.ChannelInfo.IsMultiKey &&
				previous.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
				channel.ChannelInfo.MultiKeyPollingIndex = previous.ChannelInfo.MultiKeyPollingIndex
			}
		}
	}
	channelsIDM[channel.Id] = channel
	delete(channel2advancedCustomConfig, channel.Id)
	if channel.Type == constant.ChannelTypeAdvancedCustom {
		if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
			channel2advancedCustomConfig[channel.Id] = config
		}
	}
	purgeChannelRoutingLocked(channel.Id)
	if channel.Status != common.ChannelStatusEnabled {
		return
	}
	publicModels := channel.PublicModels()
	groupModels := channel.GetOtherSettings().GroupModels
	for group := range strings.SplitSeq(channel.Group, ",") {
		models := filterGroupModels(publicModels, groupModels[group])
		if len(models) == 0 {
			continue
		}
		model2channels, exists := group2model2channels[group]
		if !exists {
			model2channels = make(map[string][]int)
			group2model2channels[group] = model2channels
		}
		for _, modelName := range models {
			model2channels[modelName] = append(model2channels[modelName], channel.Id)
			// Keep the priority ordering the full reload publishes, so routing
			// selection is identical after a targeted write.
			ordered := model2channels[modelName]
			sort.SliceStable(ordered, func(i, j int) bool {
				left, right := channelsIDM[ordered[i]], channelsIDM[ordered[j]]
				if left == nil || right == nil {
					return false
				}
				return left.GetPriority() > right.GetPriority()
			})
			model2channels[modelName] = ordered
		}
	}
}

// purgeChannelRoutingLocked drops every routing entry of one channel. The caller
// must hold channelSyncLock.
func purgeChannelRoutingLocked(id int) {
	for group, model2channels := range group2model2channels {
		for modelName, channelIDs := range model2channels {
			kept := channelIDs[:0]
			for _, channelID := range channelIDs {
				if channelID != id {
					kept = append(kept, channelID)
				}
			}
			if len(kept) == 0 {
				delete(model2channels, modelName)
				continue
			}
			model2channels[modelName] = kept
		}
		if len(model2channels) == 0 {
			delete(group2model2channels, group)
		}
	}
}

// publishUserBoundChannelIndexForChannel updates the bound-user index for exactly
// one channel, in place, instead of rebuilding it from the whole channel map. The
// caller holds channelSyncLock, so no reload can interleave a superseded index.
func publishUserBoundChannelIndexForChannel(channel *Channel) {
	userBoundChannelsLock.Lock()
	defer userBoundChannelsLock.Unlock()
	if userBoundChannels == nil {
		userBoundChannels = make(map[int][]int)
	}
	// Drop this channel from every user it was bound to before re-adding it, so a
	// removed binding or a deleted channel disappears from the index.
	for userId, ids := range userBoundChannels {
		kept := ids[:0]
		for _, channelID := range ids {
			if channelID != channel.Id {
				kept = append(kept, channelID)
			}
		}
		if len(kept) == 0 {
			delete(userBoundChannels, userId)
			continue
		}
		userBoundChannels[userId] = kept
	}
	if channel == nil || !channel.ChannelInfo.IsMultiKey {
		return
	}
	seen := make(map[int]struct{}, len(channel.ChannelInfo.MultiKeyUsers))
	for _, userId := range channel.ChannelInfo.MultiKeyUsers {
		if userId <= 0 {
			continue
		}
		if _, duplicate := seen[userId]; duplicate {
			continue
		}
		seen[userId] = struct{}{}
		ids := append(userBoundChannels[userId], channel.Id)
		slices.Sort(ids)
		userBoundChannels[userId] = ids
	}
}

// removeChannelFromUserBoundIndex drops one channel from the index. The caller
// holds channelSyncLock.
func removeChannelFromUserBoundIndex(id int) {
	userBoundChannelsLock.Lock()
	defer userBoundChannelsLock.Unlock()
	for userId, ids := range userBoundChannels {
		kept := ids[:0]
		for _, channelID := range ids {
			if channelID != id {
				kept = append(kept, channelID)
			}
		}
		if len(kept) == 0 {
			delete(userBoundChannels, userId)
			continue
		}
		userBoundChannels[userId] = kept
	}
}

// publishChannelSnapshot installs a committed row and updates the bound-user index
// for just that channel, under one lock, then advances the generation so an
// in-flight full reload cannot publish older rows afterwards.
func publishChannelSnapshot(channel *Channel) {
	if !common.MemoryCacheEnabled {
		// There is no routing snapshot, but the bound-user index still backs
		// request-path lookups. Publish it for this channel under the lock and guard
		// it with the generation, so a concurrent reload cannot replace it with a
		// snapshot that predates this commit.
		channelSyncLock.Lock()
		publishUserBoundChannelIndexForChannel(channel)
		BumpChannelCacheGeneration()
		channelSyncLock.Unlock()
		// Alias readers reject the previous channel generation. Pricing invalidation
		// stays outside channelSyncLock to preserve its lock order.
		BumpTaskAliasChannelRevision()
		InvalidatePricingCache()
		return
	}
	channelSyncLock.Lock()
	publishChannelLocked(channel)
	publishUserBoundChannelIndexForChannel(channel)
	BumpChannelCacheGeneration()
	channelSyncLock.Unlock()
	BumpTaskAliasChannelRevision()
	InvalidatePricingCache()
}

// BatchChannelPublication carries the caller's in-transaction hook and audit
// obligation for a batch channel insert.
type BatchChannelPublication struct {
	// Audit is the secret-free audit obligation committed with the rows. An empty
	// EventId records no audit here, which keeps pre-existing callers working.
	Audit AuditEventDraft
	// EgressIdentity authorizes creation of restricted channel policies.
	EgressIdentity *AuthSessionIdentity
}

// BatchInsertChannelsWithAudit inserts every channel, its allocations, its
// ability rows and one audit obligation in a single transaction, then publishes
// each created channel's routing locally.
func BatchInsertChannelsWithAudit(channels []Channel, publication BatchChannelPublication) error {
	if len(channels) == 0 {
		return nil
	}
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
			panic(r)
		}
	}()
	if err := validateChannelEgressPolicyForInsert(tx, channels, publication.EgressIdentity); err != nil {
		tx.Rollback()
		return err
	}
	// Insert in bounded chunks. The rows are inserted as pointer slices so GORM
	// fills each generated ID on the caller's own elements; a value chunk would
	// only populate a copy and the caller would never see the new IDs.
	for start := 0; start < len(channels); start += 50 {
		end := min(start+50, len(channels))
		chunk := make([]*Channel, 0, end-start)
		for i := start; i < end; i++ {
			chunk = append(chunk, &channels[i])
		}
		if err := tx.Create(&chunk).Error; err != nil {
			tx.Rollback()
			return err
		}
		for _, chunkChannel := range chunk {
			chunkChannel.ChannelInfo.KeyEntryRevision = 0
			chunkChannel.ChannelInfo.AuthorizationEpoch = 0
			if err := CreateChannelKeyEntries(tx, chunkChannel); err != nil {
				tx.Rollback()
				return err
			}
			if err := tx.Model(&Channel{}).Where("id = ?", chunkChannel.Id).UpdateColumn("channel_info", chunkChannel.ChannelInfo).Error; err != nil {
				tx.Rollback()
				return err
			}
			if err := chunkChannel.AddAbilities(tx); err != nil {
				tx.Rollback()
				return err
			}
		}
	}
	if publication.Audit.EventId != "" {
		if _, err := EnqueueAuditEventTx(tx, publication.Audit); err != nil {
			tx.Rollback()
			return err
		}
	}
	// The committed rows are read back through the projection inside the same
	// transaction, so publication never depends on a post-commit read.
	committed := make([]*Channel, 0, len(channels))
	for i := range channels {
		snapshot, err := loadChannelRoutingSnapshot(tx, channels[i].Id)
		if err != nil {
			tx.Rollback()
			return err
		}
		committed = append(committed, snapshot)
	}
	if err := bumpSyncTopic(tx, SyncTopicChannels); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	// Publish the whole batch once, with one generation change and pricing
	// invalidation. The durable task performs the full reload asynchronously.
	publishChannelBatch(committed)
	return nil
}

// publishChannelBatch installs several committed rows under one lock, updates the
// bound index once for the batch, and advances the generation once.
func publishChannelBatch(channels []*Channel) {
	if len(channels) == 0 {
		return
	}
	if !common.MemoryCacheEnabled {
		// No routing snapshot, but the bound index still backs request-path
		// lookups. Update it for the batch and guard it with the generation.
		channelSyncLock.Lock()
		for _, channel := range channels {
			publishUserBoundChannelIndexForChannel(channel)
		}
		BumpChannelCacheGeneration()
		channelSyncLock.Unlock()
		// Alias freshness follows the generation; pricing invalidation must stay
		// outside channelSyncLock (lock-order requirement).
		BumpTaskAliasChannelRevision()
		InvalidatePricingCache()
		return
	}
	channelSyncLock.Lock()
	for _, channel := range channels {
		publishChannelLocked(channel)
		publishUserBoundChannelIndexForChannel(channel)
	}
	BumpChannelCacheGeneration()
	channelSyncLock.Unlock()
	BumpTaskAliasChannelRevision()
	InvalidatePricingCache()
}

// UpdateChannelHiddenAtomic changes display visibility without publishing a
// partial routing snapshot. The owning row serializes visibility with route
// saves on every node; publication serializes management writes on this node.
func UpdateChannelHiddenAtomic(ctx context.Context, channelID int, hidden bool) error {
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	return ChannelBudgetTransaction(ctx, channelID, func(tx *gorm.DB) error {
		var stored Channel
		if err := tx.Select("id", "hidden", "other_info").First(&stored, channelID).Error; err != nil {
			return err
		}
		if stored.Hidden == hidden {
			return nil
		}
		info := make(map[string]common.RawMessage)
		if stored.OtherInfo != "" {
			if err := common.UnmarshalJsonStr(stored.OtherInfo, &info); err != nil {
				return err
			}
			if info == nil {
				info = make(map[string]common.RawMessage)
			}
		}
		// Match the ordinary channels sync write's lock order and fields, but
		// retain this insert's own ID. MAX(topic) can belong to another writer.
		var newest SystemTask
		if err := lockForUpdate(tx).Select("id").Where("type = ?", SyncTaskType(SyncTopicChannels)).Order("id desc").Limit(1).Find(&newest).Error; err != nil {
			return err
		}
		taskID, err := GenerateSystemTaskID()
		if err != nil {
			return err
		}
		payload, err := marshalSystemTaskJSON(SyncTaskPayload{Node: common.NodeName})
		if err != nil {
			return err
		}
		task := SystemTask{TaskID: taskID, Type: SyncTaskType(SyncTopicChannels), Status: SystemTaskStatusPending, Payload: payload}
		if err := tx.Create(&task).Error; err != nil {
			return err
		}
		revision, err := common.Marshal(strconv.FormatInt(task.ID, 10))
		if err != nil {
			return err
		}
		info["visibility_revision"] = revision
		encoded, err := common.Marshal(info)
		if err != nil {
			return err
		}
		return tx.Model(&Channel{}).Where("id = ?", channelID).Updates(map[string]any{"hidden": hidden, "other_info": string(encoded)}).Error
	})
}

// UpdateChannelStatusAtomic applies a whole-channel management status change.
// The channel, abilities and sync obligation commit together before publication;
// individual allocation status and scope are preserved, including disabled keys.
func UpdateChannelStatusAtomic(channelID int, status int, reason string) (bool, error) {
	return updateChannelStatusAtomic(channelID, status, reason, nil)
}

// updateChannelStatusAtomic applies the status change only while requiredTag
// accepts the locked row's tag. A tag batch reads its candidate ids before the
// per-row transactions, so a row another writer moved out of the tag after that
// read is skipped without touching its status, epoch, routing or sync obligation.
func updateChannelStatusAtomic(channelID int, status int, reason string, requiredTag *string) (bool, error) {
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	pollingLock := GetChannelPollingLock(channelID)
	pollingLock.Lock()
	defer pollingLock.Unlock()
	var committed *Channel
	err := ChannelBudgetTransaction(context.Background(), channelID, func(tx *gorm.DB) error {
		stored, err := loadChannelRoutingSnapshot(tx, channelID)
		if err != nil {
			return err
		}
		if requiredTag != nil && stored.GetTag() != *requiredTag {
			return nil
		}
		// A request failure must not replace an administrator's manual disable, so
		// automatic recovery cannot re-enable the channel later. Same guard the
		// in-place status path applies before it writes.
		if status == common.ChannelStatusAutoDisabled && stored.Status == common.ChannelStatusManuallyDisabled {
			return nil
		}
		info := stored.GetOtherInfo()
		overridesKeyExhaustion := stored.ChannelInfo.IsMultiKey &&
			status == common.ChannelStatusManuallyDisabled && reason != ChannelStatusReasonAllKeysDisabled &&
			info["status_reason"] == ChannelStatusReasonAllKeysDisabled
		if stored.Status == status && !overridesKeyExhaustion {
			return nil
		}
		previous := *stored
		updates := map[string]any{}
		// A multi-key channel keeps its per-allocation state: the same handler the
		// in-place path uses decides whether the channel status follows its keys,
		// so no key status, reason or cursor is overwritten by this write.
		if stored.ChannelInfo.IsMultiKey {
			handlerMultiKeyUpdate(stored, "", status, reason)
			updates["status"] = stored.Status
			updates["channel_info"] = stored.ChannelInfo
			// The status reason lives in other_info; the in-place path always
			// writes it, so a manual or tag disable replaces the key-exhaustion
			// reason that would otherwise let a later key enable reopen the channel.
			updates["other_info"] = stored.OtherInfo
		} else {
			stored.Status = status
			info["status_reason"] = reason
			info["status_time"] = common.GetTimestamp()
			stored.SetOtherInfo(info)
			updates["status"] = stored.Status
			updates["other_info"] = stored.OtherInfo
		}
		if err := stored.ReconcileAuthorizationEpoch(&previous); err != nil {
			return err
		}
		updates["channel_info"] = stored.ChannelInfo
		if err := tx.Model(&Channel{}).Where("id = ?", channelID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&Ability{}).Where("channel_id = ?", channelID).
			Select("enabled").Update("enabled", stored.Status == common.ChannelStatusEnabled).Error; err != nil {
			return err
		}
		if err := bumpSyncTopic(tx, SyncTopicChannels); err != nil {
			return err
		}
		committed = stored
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil || committed == nil {
		return false, err
	}
	publishChannelSnapshot(committed)
	return true, nil
}

// ChannelConfigEdit collects the configuration a channel edit changes and the
// optional key/mode edit reconciled against the authoritative allocation rows in
// the same transaction.
type ChannelConfigEdit struct {
	// PreLock acquires cross-row policy fences before the owning channel lock.
	PreLock func(tx *gorm.DB) error
	// EgressIdentity is the authenticated browser session making any policy change.
	EgressIdentity *AuthSessionIdentity
	// Validate runs after the effective locked edit is assembled and before SQL writes.
	Validate func(tx *gorm.DB, baseline, stored *Channel) error
	// Apply writes the requested configuration columns onto the freshly read row.
	// It runs inside the transaction after the row is locked, so a stale request
	// snapshot cannot put back a key or scope another writer replaced. baseline is
	// the same locked row before the edit was applied, for changed-field reporting.
	Apply func(baseline *Channel, stored *Channel) error
	// EditKeys is the caller's mutation of the locked row. The key/allocation
	// reconciliation itself is always reconcileLockedKeyEdit, so the atomic edit
	// cannot drift from UpdateChannelLocked's invariants.
	EditKeys func(tx *gorm.DB, stored *Channel) error
	// Audit is the secret-free audit obligation committed with the edit.
	Audit AuditEventDraft
	// Prepare runs after the row is saved and before commit, with the committed
	// row, and returns the audit obligation to enqueue. Returning the draft is
	// what makes the enqueue see the committed state: the caller's copy of this
	// struct is never written back.
	Prepare func(stored *Channel) (AuditEventDraft, error)
}

// removedChannelModels lists the model names that a catalog write dropped. The
// comparison is exact and order-independent, so unrelated reordering never
// invalidates a measurement.
func removedChannelModels(before, after string) []string {
	if before == "" {
		return nil
	}
	remaining := make(map[string]struct{})
	for _, name := range strings.Split(after, ",") {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			remaining[trimmed] = struct{}{}
		}
	}
	removed := []string{}
	for _, name := range strings.Split(before, ",") {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		if _, kept := remaining[trimmed]; !kept {
			removed = append(removed, trimmed)
		}
	}
	return removed
}

// UpdateChannelConfigAtomic applies a configuration edit and an optional locked
// key edit with the ability rows and the audit obligation in one transaction,
// then publishes the committed routing locally.
func UpdateChannelConfigAtomic(channelID int, edit ChannelConfigEdit) (*Channel, error) {
	return updateChannelConfigAtomic(channelID, edit, nil)
}

// updateChannelConfigAtomic applies edit only while requiredTag accepts the
// locked row's tag, so a tag batch never edits a row that was moved out of the
// tag after the candidate ids were read. A skipped row changes nothing.
func updateChannelConfigAtomic(channelID int, edit ChannelConfigEdit, requiredTag *string) (*Channel, error) {
	if channelID <= 0 {
		return nil, ErrChannelKeyEntryNotFound
	}
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()
	pollingLock := GetChannelPollingLock(channelID)
	pollingLock.Lock()
	defer pollingLock.Unlock()
	var committed *Channel
	var keyChanged bool
	err := ChannelBudgetTransactionWithPreLock(context.Background(), channelID, edit.PreLock, func(tx *gorm.DB) error {
		var stored Channel
		if err := tx.First(&stored, channelID).Error; err != nil {
			return err
		}
		if requiredTag != nil && stored.GetTag() != *requiredTag {
			return nil
		}
		// baseline keeps the locked row as committed before this edit, so a
		// changed-field report never compares against a stale pre-transaction read.
		baseline := stored
		updates, changedKey, _, _, err := reconcileLockedKeyEdit(tx, &stored, func(channel *Channel) error {
			if edit.EditKeys != nil {
				if err := edit.EditKeys(tx, channel); err != nil {
					return err
				}
			}
			if edit.Apply == nil {
				return nil
			}
			if err := edit.Apply(&baseline, channel); err != nil {
				return err
			}
			// Older editors omit additive settings. Merge only after locking so
			// they cannot restore the pre-transaction URL pool over a newer save.
			if err := channel.PreserveUpstreamSettings(&baseline); err != nil {
				return err
			}
			if err := channel.NormalizeUpstreamSettings(); err != nil {
				return err
			}
			if channel.Type != constant.ChannelTypeOpenAI && channel.Type != constant.ChannelTypeAnthropic {
				for _, protocol := range baseline.ChannelInfo.MultiKeyUpstreamProtocols {
					if protocol != "" && protocol != kitdto.ChannelUpstreamProtocolInherit {
						return errors.New("upstream_protocol is only supported for OpenAI and Anthropic channels")
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		keyChanged = changedKey
		if err := EgressChannelPolicyChangedTx(tx, &baseline, &stored, edit.EgressIdentity); err != nil {
			return err
		}
		if edit.Validate != nil {
			if err := edit.Validate(tx, &baseline, &stored); err != nil {
				return err
			}
		}
		if edit.Apply != nil {
			if err := invalidateChannelCheckinTx(tx, &baseline, &stored); err != nil {
				return err
			}
			// stored now carries both the requested configuration and the reconciled
			// key projection, so writing it keeps the row, the allocation rows and the
			// ability rows describing the same set of keys and scopes.
			if err := tx.Model(&Channel{}).Where("id = ?", channelID).Omit("hidden").Updates(&stored).Error; err != nil {
				return err
			}
			// Struct updates omit zero strings. Persist a cleared catalog before
			// deriving abilities and publishing the committed row in this transaction.
			if stored.Models == "" && baseline.Models != "" {
				if err := tx.Model(&Channel{}).Where("id = ?", channelID).Update("models", "").Error; err != nil {
					return err
				}
			}
			// A model removed from the catalog loses its sampled pair in this same
			// transaction. Without this, removing and re-adding the model would let
			// an old percentage (or a late running result) become current again.
			removed := removedChannelModels(baseline.Models, stored.Models)
			if err := DeleteChannelModelFingerprintModelsTx(tx, channelID, removed); err != nil {
				return err
			}
		} else if len(updates) > 0 {
			if err := tx.Model(&Channel{}).Where("id = ?", channelID).Updates(updates).Error; err != nil {
				return err
			}
		}
		if err := stored.UpdateAbilities(tx); err != nil {
			return err
		}
		audit := edit.Audit
		if edit.Prepare != nil {
			prepared, err := edit.Prepare(&stored)
			if err != nil {
				return err
			}
			audit = prepared
		}
		if audit.EventId != "" {
			if _, err := EnqueueAuditEventTx(tx, audit); err != nil {
				return err
			}
		}
		// Read the committed row back through the projection inside this same
		// transaction: publication must not depend on a later read that can fail.
		snapshot, err := loadChannelRoutingSnapshot(tx, channelID)
		if err != nil {
			return err
		}
		committed = snapshot
		return bumpSyncTopic(tx, SyncTopicChannels)
	})
	if err != nil {
		return nil, err
	}
	if committed == nil {
		return nil, nil
	}
	if keyChanged {
		CacheUpdateChannelKey(channelID, committed.Key)
	}
	publishChannelSnapshot(committed)
	return committed, nil
}

// RefreshChannelRouting reloads only one already-committed channel and publishes
// its authoritative allocations, routes and bindings before a management reply.
// Callers may already hold the polling lock; do not acquire publicationLock here
// (configuration writes acquire those locks in the opposite order).
func RefreshChannelRouting(channelID int) error {
	for range 3 {
		generation := ChannelCacheGeneration()
		stored, err := loadChannelRoutingSnapshot(DB, channelID)
		if err != nil {
			return err
		}
		channelSyncLock.Lock()
		if ChannelCacheGeneration() != generation {
			channelSyncLock.Unlock()
			continue
		}
		if common.MemoryCacheEnabled {
			publishChannelLocked(stored)
		}
		publishUserBoundChannelIndexForChannel(stored)
		BumpChannelCacheGeneration()
		channelSyncLock.Unlock()
		BumpTaskAliasChannelRevision()
		InvalidatePricingCache()
		return nil
	}
	return errors.New("channel routing changed during publication; retry the operation")
}

// CacheRemoveChannel unpublishes one channel from the routing snapshot: it can no
// longer be routed to and no longer appears in the channel map.
func CacheRemoveChannel(id int) {
	channelSyncLock.Lock()
	delete(channelsIDM, id)
	delete(channel2advancedCustomConfig, id)
	purgeChannelRoutingLocked(id)
	removeChannelFromUserBoundIndex(id)
	BumpChannelCacheGeneration()
	channelSyncLock.Unlock()
	// Alias readers reject the previous generation. Pricing invalidation must run
	// outside channelSyncLock: InvalidatePricingCache takes updatePricingLock,
	// which nests channelSyncLock.RLock, so holding it here would be an AB-BA
	// deadlock.
	BumpTaskAliasChannelRevision()
	InvalidatePricingCache()
}
