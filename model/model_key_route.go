package model

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

var (
	ErrModelKeyRouteInvalid  = errors.New("Invalid key route order")
	ErrModelKeyRouteConflict = errors.New("Key route changed. Refresh and try again.")
	modelKeyRouteIndex       map[string]map[string][]KeyRouteRef
)

// ModelKeyRoute stores a stable allocation's position in an exact model/group
// scope. The digest, rather than a database collation, identifies the scope.
type ModelKeyRoute struct {
	ScopeKey   string `json:"scope_key" gorm:"type:char(64);primaryKey"`
	Model      string `json:"model" gorm:"type:varchar(255);not null"`
	GroupName  string `json:"group_name" gorm:"type:varchar(64);not null"`
	KeyEntryId int64  `json:"key_entry_id,string" gorm:"primaryKey;autoIncrement:false;index"`
	ChannelId  int    `json:"channel_id" gorm:"not null;index"`
	Position   int    `json:"position" gorm:"not null"`
	UpdatedAt  int64  `json:"updated_at" gorm:"type:bigint;autoCreateTime:false;autoUpdateTime:false"`
}

type KeyRouteRef struct {
	ChannelID int
	EntryID   int64
}

// ModelKeyRouteItem deliberately contains no credential or credential preview.
// ChannelPriority is the effective model/group priority used by default order.
type ModelKeyRouteItem struct {
	ChannelID       int    `json:"channel_id"`
	ChannelName     string `json:"channel_name"`
	ChannelType     int    `json:"channel_type"`
	ChannelStatus   int    `json:"channel_status"`
	ChannelPriority int64  `json:"channel_priority"`
	EntryID         int64  `json:"entry_id,string"`
	KeyIndex        int    `json:"key_index"`
	KeyName         string `json:"key_name"`
	KeyStatus       int    `json:"key_status"`
	BoundUserID     int    `json:"bound_user_id"`
	New             bool   `json:"new"`
	// ConcurrencyOverride is an internal projection from the stable allocation;
	// the controller resolves inheritance against the channel setting.
	ConcurrencyOverride *int `json:"-"`
}

type ModelKeyRouteOrder struct {
	Model       string              `json:"model"`
	Group       string              `json:"group"`
	Custom      bool                `json:"custom"`
	CustomScope string              `json:"custom_scope"`
	Revision    string              `json:"revision"`
	Items       []ModelKeyRouteItem `json:"items"`
}

type modelKeyRouteCandidate struct {
	Item            ModelKeyRouteItem `json:"item"`
	Weight          uint              `json:"weight"`
	EntryRevision   int64             `json:"entry_revision"`
	ChannelRevision int64             `json:"channel_revision"`
}

type modelKeyRouteSnapshot struct {
	Model            string                   `json:"model"`
	Group            string                   `json:"group"`
	PriorityRevision string                   `json:"priority_revision"`
	Visibility       []modelChannelVisibility `json:"visibility"`
	Candidates       []modelKeyRouteCandidate `json:"candidates"`
	AllGroups        []ModelKeyRoute          `json:"all_groups"`
	GroupRows        []ModelKeyRoute          `json:"group_rows"`
}

func loadModelKeyRouteIndex() (map[string]map[string][]KeyRouteRef, error) {
	var rows []ModelKeyRoute
	if err := DB.Order("position, key_entry_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	index := make(map[string]map[string][]KeyRouteRef)
	for _, row := range rows {
		if row.ScopeKey != modelChannelPriorityScopeKey(row.Model, row.GroupName) || row.KeyEntryId <= 0 || row.ChannelId <= 0 || row.Position < 0 {
			return nil, ErrModelKeyRouteInvalid
		}
		if index[row.Model] == nil {
			index[row.Model] = make(map[string][]KeyRouteRef)
		}
		index[row.Model][row.GroupName] = append(index[row.Model][row.GroupName], KeyRouteRef{ChannelID: row.ChannelId, EntryID: row.KeyEntryId})
	}
	return index, nil
}

// modelKeyRouteCandidateChannels mirrors exact-first routing while retaining
// disabled abilities for the console. Filter exact Go strings after SQL so
// case-insensitive database collations cannot merge different model scopes.
func modelKeyRouteCandidateChannels(db *gorm.DB, modelName, group string, enabledOnly, locking bool) (string, []int, error) {
	names := []string{modelName}
	if normalized := ratio_setting.RoutingMatchModelName(modelName); normalized != "" && normalized != modelName {
		names = append(names, normalized)
	}
	query := db.Where("model IN ?", names)
	if group != "" {
		query = query.Where(commonGroupCol+" = ?", group)
	}
	if enabledOnly {
		query = query.Where("enabled = ?", true)
	}
	if locking {
		query = lockForUpdate(query)
	}
	var abilities []Ability
	if err := query.Order("channel_id").Find(&abilities).Error; err != nil {
		return "", nil, err
	}
	for _, name := range names {
		ids := make(map[int]struct{})
		for _, ability := range abilities {
			if ability.Model != name || group != "" && ability.Group != group || enabledOnly && !ability.Enabled {
				continue
			}
			ids[ability.ChannelId] = struct{}{}
		}
		if len(ids) == 0 {
			continue
		}
		result := make([]int, 0, len(ids))
		for id := range ids {
			result = append(result, id)
		}
		slices.Sort(result)
		return name, result, nil
	}
	return modelName, []int{}, nil
}

// loadModelKeyRouteScopes current-reads both applicable scopes for mutations.
// The caller locks owning channels first, matching allocation/priority writers.
func loadModelKeyRouteScopes(db *gorm.DB, modelName, group string, locking bool) ([]ModelKeyRoute, []ModelKeyRoute, error) {
	keys := []string{modelChannelPriorityScopeKey(modelName, "")}
	if group != "" {
		keys = append(keys, modelChannelPriorityScopeKey(modelName, group))
	}
	query := db.Where("scope_key IN ?", keys).Order("scope_key, position, key_entry_id")
	if locking {
		query = lockForUpdate(query)
	}
	var rows []ModelKeyRoute
	if err := query.Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	allGroups, groupRows := []ModelKeyRoute{}, []ModelKeyRoute{}
	for _, row := range rows {
		if row.Model != modelName || row.ScopeKey != modelChannelPriorityScopeKey(row.Model, row.GroupName) {
			continue
		}
		if row.KeyEntryId <= 0 || row.ChannelId <= 0 || row.Position < 0 {
			return nil, nil, ErrModelKeyRouteInvalid
		}
		if row.GroupName == "" {
			allGroups = append(allGroups, row)
		} else if group != "" && row.GroupName == group {
			groupRows = append(groupRows, row)
		}
	}
	return allGroups, groupRows, nil
}

// ModelKeyRouteFor returns a copy of the saved order for the routed model. The
// concrete group wins whenever it has rows, even when those allocations have
// since become ineligible; selection revalidates each stable reference.
func ModelKeyRouteFor(group, modelName string) []KeyRouteRef {
	if modelName == "" {
		return nil
	}
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()
		routedModel := modelName
		if len(group2model2channels[group][routedModel]) == 0 {
			routedModel = ratio_setting.RoutingMatchModelName(modelName)
		}
		groups := modelKeyRouteIndex[routedModel]
		if len(groups[group]) > 0 {
			return slices.Clone(groups[group])
		}
		return slices.Clone(groups[""])
	}
	var refs []KeyRouteRef
	err := DB.Transaction(func(tx *gorm.DB) error {
		routedModel, ids, err := modelKeyRouteCandidateChannels(tx, modelName, group, true, false)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			routedModel = ratio_setting.RoutingMatchModelName(modelName)
		}
		allGroups, groupRows, err := loadModelKeyRouteScopes(tx, routedModel, group, false)
		if err != nil {
			return err
		}
		rows := allGroups
		if len(groupRows) > 0 {
			rows = groupRows
		}
		for _, row := range rows {
			refs = append(refs, KeyRouteRef{ChannelID: row.ChannelId, EntryID: row.KeyEntryId})
		}
		return nil
	})
	if err != nil {
		common.SysLog(common.LogText("failed to load model key routes for routing: %s", err.Error()))
		return nil
	}
	return refs
}

// appendModelKeyRouteRemainder projects the Keys of ids that serve modelName and
// are absent from the saved order. It matches the console's appended (New)
// candidates: serving Key, enabled status, effective priority, weight, channel
// identity and Key position. User-bound and request-filter eligibility belong to
// the request, so the caller revalidates every returned Key.
func appendModelKeyRouteRemainder(candidates []modelKeyRouteCandidate, cached bool, lookup func(channelID int) *Channel, saved map[int64]struct{}, refs []KeyRouteRef) []KeyRouteRef {
	slices.SortFunc(candidates, func(left, right modelKeyRouteCandidate) int {
		if priority := cmp.Compare(right.Item.ChannelPriority, left.Item.ChannelPriority); priority != 0 {
			return priority
		}
		if weight := cmp.Compare(right.Weight, left.Weight); weight != 0 {
			return weight
		}
		if channelID := cmp.Compare(left.Item.ChannelID, right.Item.ChannelID); channelID != 0 {
			return channelID
		}
		return cmp.Compare(left.Item.KeyIndex, right.Item.KeyIndex)
	})
	for _, candidate := range candidates {
		item := candidate.Item
		if _, exists := saved[item.EntryID]; exists {
			continue
		}
		// A cached entry carries raw Key text: report its real enabled status.
		if cached {
			channel := lookup(item.ChannelID)
			if channel == nil || channel.Status != common.ChannelStatusEnabled || !channel.keyEnabled(item.KeyIndex) {
				continue
			}
		}
		refs = append(refs, KeyRouteRef{ChannelID: item.ChannelID, EntryID: item.EntryID})
	}
	return refs
}

// ModelKeyRouteRemainderFor returns the Keys that serve modelName in group but
// are not in the saved order, in the order the console appends them (New Keys
// last). Routing tries them after the saved order and before the ordinary
// priority fallback, without storing new rows.
func ModelKeyRouteRemainderFor(group, modelName string) []KeyRouteRef {
	if modelName == "" {
		return nil
	}
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()
		routedModel := modelName
		if len(group2model2channels[group][routedModel]) == 0 {
			routedModel = ratio_setting.RoutingMatchModelName(modelName)
		}
		groups := modelKeyRouteIndex[routedModel]
		rows := groups[""]
		if len(groups[group]) > 0 {
			rows = groups[group]
		}
		if len(rows) == 0 {
			return nil
		}
		saved := make(map[int64]struct{}, len(rows))
		for _, row := range rows {
			saved[row.EntryID] = struct{}{}
		}
		candidates := make([]modelKeyRouteCandidate, 0, len(group2model2channels[group][routedModel]))
		for _, id := range group2model2channels[group][routedModel] {
			channel := channelsIDM[id]
			if channel == nil || channel.Status != common.ChannelStatusEnabled {
				continue
			}
			priority := effectiveChannelPriorityLocked(group, routedModel, channel)
			var weight uint
			if channel.Weight != nil {
				weight = *channel.Weight
			}
			for index := range channel.GetKeys() {
				if !channel.keyEnabled(index) || !channel.KeyServesModel(index, modelName) {
					continue
				}
				candidates = append(candidates, modelKeyRouteCandidate{
					Item:   ModelKeyRouteItem{ChannelID: channel.Id, EntryID: channel.KeyEntryIDs[index], KeyIndex: index, ChannelPriority: priority},
					Weight: weight,
				})
			}
		}
		return appendModelKeyRouteRemainder(candidates, true, func(channelID int) *Channel {
			return channelsIDM[channelID]
		}, saved, nil)
	}
	var refs []KeyRouteRef
	err := DB.Transaction(func(tx *gorm.DB) error {
		routedModel, ids, err := modelKeyRouteCandidateChannels(tx, modelName, group, true, false)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			routedModel = ratio_setting.RoutingMatchModelName(modelName)
		}
		allGroups, groupRows, err := loadModelKeyRouteScopes(tx, routedModel, group, false)
		if err != nil {
			return err
		}
		rows := allGroups
		if len(groupRows) > 0 {
			rows = groupRows
		}
		if len(rows) == 0 {
			return nil
		}
		saved := make(map[int64]struct{}, len(rows))
		for _, row := range rows {
			saved[row.KeyEntryId] = struct{}{}
		}
		channels := make([]*Channel, 0, len(ids))
		entriesByChannel := make(map[int][]ChannelKeyEntry, len(ids))
		if err := tx.Select("id", "name", "type", "status", "weight", "priority", "models", "model_mapping", "channel_info").
			Where("id IN ?", ids).Find(&channels).Error; err != nil {
			return err
		}
		var entries []ChannelKeyEntry
		if err := tx.Select("id", "channel_id", "position", "status", "scope_mode", "upstream_protocol", "models", "model_mapping", "model_mapping_mode").
			Where("channel_id IN ? AND retired_at = 0", ids).Order("channel_id, id").Find(&entries).Error; err != nil {
			return err
		}
		for _, entry := range entries {
			entriesByChannel[entry.ChannelId] = append(entriesByChannel[entry.ChannelId], entry)
		}
		// Read the overrides inside this transaction: a second pool connection
		// would deadlock on SQLite, which runs with a single connection.
		allGroupPriorities, groupPriorities, err := loadModelChannelPriorityScopeRows(tx, routedModel, group, false)
		if err != nil {
			return err
		}
		priorities := make(map[int]int64, len(allGroupPriorities)+len(groupPriorities))
		maps.Copy(priorities, allGroupPriorities)
		maps.Copy(priorities, groupPriorities)
		candidates := make([]modelKeyRouteCandidate, 0, len(entries))
		for _, channel := range channels {
			// A channel that stopped serving the model keeps its saved rows but
			// contributes no appended Key.
			if channel.Status != common.ChannelStatusEnabled {
				continue
			}
			channelEntries := entriesByChannel[channel.Id]
			slices.SortFunc(channelEntries, func(left, right ChannelKeyEntry) int {
				if position := cmp.Compare(left.Position, right.Position); position != 0 {
					return position
				}
				return cmp.Compare(left.Id, right.Id)
			})
			if err := channel.applyKeyEntryProjection(channelEntries); err != nil {
				return err
			}
			priority := channel.GetPriority()
			if value, ok := priorities[channel.Id]; ok {
				priority = value
			}
			var weight uint
			if channel.Weight != nil {
				weight = *channel.Weight
			}
			for index, entry := range channelEntries {
				if entry.Status != common.ChannelStatusEnabled || !channel.KeyServesModel(index, modelName) {
					continue
				}
				candidates = append(candidates, modelKeyRouteCandidate{
					Item:   ModelKeyRouteItem{ChannelID: channel.Id, EntryID: entry.Id, KeyIndex: index, ChannelPriority: priority},
					Weight: weight,
				})
			}
		}
		refs = appendModelKeyRouteRemainder(candidates, false, nil, saved, refs)
		return nil
	})
	if err != nil {
		common.SysLog(common.LogText("failed to load model key route remainder for routing: %s", err.Error()))
		return nil
	}
	return refs
}

func readModelKeyRouteSnapshot(db *gorm.DB, modelName, group string, locking, allowEmpty bool) (modelKeyRouteSnapshot, error) {
	if modelName == "" || group == "auto" || !utf8.ValidString(modelName) || !utf8.ValidString(group) ||
		utf8.RuneCountInString(modelName) > 255 || utf8.RuneCountInString(group) > 64 ||
		strings.ContainsRune(modelName, '\x00') || strings.ContainsRune(group, '\x00') {
		return modelKeyRouteSnapshot{}, ErrModelKeyRouteInvalid
	}
	routedModel, ids, err := modelKeyRouteCandidateChannels(db, modelName, group, false, false)
	if err != nil {
		return modelKeyRouteSnapshot{}, err
	}
	discoveredAll, discoveredGroup, err := loadModelKeyRouteScopes(db, routedModel, group, false)
	if err != nil {
		return modelKeyRouteSnapshot{}, err
	}
	ownerIDs := slices.Clone(ids)
	for _, rows := range [][]ModelKeyRoute{discoveredAll, discoveredGroup} {
		for _, row := range rows {
			ownerIDs = append(ownerIDs, row.ChannelId)
		}
	}
	slices.Sort(ownerIDs)
	ownerIDs = slices.Compact(ownerIDs)
	channels := make([]*Channel, 0, len(ownerIDs))
	entriesByChannel := make(map[int][]ChannelKeyEntry, len(ids))
	ctx := db.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	projectionDB := db.WithContext(WithBatchedChannelKeyEntries(ctx))
	for chunk := range slices.Chunk(ownerIDs, channelKeyEntryProjectionChunk) {
		query := projectionDB.Select("id", "name", "type", "status", "hidden", "other_info", "weight", "priority", "models", "model_mapping", "channel_info").Where("id IN ?", chunk).Order("id")
		if locking {
			query = lockForUpdate(query)
		}
		var batch []*Channel
		if err := query.Find(&batch).Error; err != nil {
			return modelKeyRouteSnapshot{}, err
		}
		channels = append(channels, batch...)
	}
	channelSet := make(map[int]struct{}, len(channels))
	for _, channel := range channels {
		channelSet[channel.Id] = struct{}{}
	}
	for _, id := range ids {
		if _, exists := channelSet[id]; !exists {
			return modelKeyRouteSnapshot{}, ErrModelKeyRouteConflict
		}
	}
	if locking {
		// The initial discovery can predate a channel edit while waiting for
		// its lock. Current-read abilities before accepting the candidate set.
		currentModel, currentIDs, err := modelKeyRouteCandidateChannels(db, modelName, group, false, true)
		if err != nil {
			return modelKeyRouteSnapshot{}, err
		}
		if currentModel != routedModel || !slices.Equal(currentIDs, ids) {
			return modelKeyRouteSnapshot{}, ErrModelKeyRouteConflict
		}
	}
	for chunk := range slices.Chunk(ids, channelKeyEntryProjectionChunk) {
		// Neither the read projection nor the revision needs a credential.
		query := db.Select("id", "channel_id", "position", "bound_user_id", "scope_mode", "upstream_protocol", "models", "model_mapping", "model_mapping_mode", "name", "remark", "max_concurrent_requests", "status", "config_revision").
			Where("channel_id IN ? AND retired_at = 0", chunk).Order("channel_id, id")
		if locking {
			query = lockForUpdate(query)
		}
		var entries []ChannelKeyEntry
		if err := query.Find(&entries).Error; err != nil {
			return modelKeyRouteSnapshot{}, err
		}
		for _, entry := range entries {
			entriesByChannel[entry.ChannelId] = append(entriesByChannel[entry.ChannelId], entry)
		}
	}
	allPriorities, groupPriorities, err := loadModelChannelPriorityScopeRows(db, routedModel, group, locking)
	if err != nil {
		return modelKeyRouteSnapshot{}, err
	}
	snapshot := modelKeyRouteSnapshot{Model: routedModel, Group: group, Candidates: []modelKeyRouteCandidate{}}
	snapshot.AllGroups, snapshot.GroupRows, err = loadModelKeyRouteScopes(db, routedModel, group, locking)
	if err != nil {
		return modelKeyRouteSnapshot{}, err
	}
	if !allowEmpty && len(ids) == 0 && len(snapshot.AllGroups) == 0 && len(snapshot.GroupRows) == 0 {
		return modelKeyRouteSnapshot{}, ErrModelKeyRouteInvalid
	}
	if locking {
		for _, rows := range [][]ModelKeyRoute{snapshot.AllGroups, snapshot.GroupRows} {
			for _, row := range rows {
				if !slices.Contains(ownerIDs, row.ChannelId) {
					return modelKeyRouteSnapshot{}, ErrModelKeyRouteConflict
				}
			}
		}
	}
	for _, channel := range channels {
		visibility, err := modelChannelVisibilityFor(channel)
		if err != nil {
			return modelKeyRouteSnapshot{}, err
		}
		snapshot.Visibility = append(snapshot.Visibility, visibility)
	}
	snapshot.PriorityRevision, err = modelChannelPriorityRevision(routedModel, group, channels, allPriorities, groupPriorities, ids)
	if err != nil {
		return modelKeyRouteSnapshot{}, err
	}
	for _, channel := range channels {
		entries := entriesByChannel[channel.Id]
		slices.SortFunc(entries, func(left, right ChannelKeyEntry) int {
			if position := cmp.Compare(left.Position, right.Position); position != 0 {
				return position
			}
			return cmp.Compare(left.Id, right.Id)
		})
		if err := channel.applyKeyEntryProjection(entries); err != nil {
			return modelKeyRouteSnapshot{}, err
		}
		priority := channel.GetPriority()
		if value, ok := allPriorities[channel.Id]; ok {
			priority = value
		}
		if value, ok := groupPriorities[channel.Id]; group != "" && ok {
			priority = value
		}
		var weight uint
		if channel.Weight != nil {
			weight = *channel.Weight
		}
		for index, entry := range entries {
			if !channel.KeyServesModel(index, modelName) {
				continue
			}
			keyName := entry.Name
			if keyName == "" {
				keyName = entry.Remark
			}
			concurrency := entry.MaxConcurrentRequests
			if groupID := channel.ChannelInfo.KeyConcurrencyGroups[formatKeyEntryID(entry.Id)]; groupID > 0 {
				group, exists := channel.ConcurrencyGroup(groupID)
				if !exists {
					return modelKeyRouteSnapshot{}, ErrModelKeyRouteInvalid
				}
				concurrency = common.GetPointer(group.MaxConcurrentRequests)
			}
			snapshot.Candidates = append(snapshot.Candidates, modelKeyRouteCandidate{
				Item: ModelKeyRouteItem{
					ChannelID: channel.Id, ChannelName: channel.Name, ChannelType: channel.Type,
					ChannelStatus: channel.Status, ChannelPriority: priority, EntryID: entry.Id,
					KeyIndex: index, KeyName: keyName, KeyStatus: entry.Status, BoundUserID: entry.BoundUserId,
					ConcurrencyOverride: concurrency,
				},
				Weight: weight, EntryRevision: entry.ConfigRevision, ChannelRevision: channel.ChannelInfo.KeyEntryRevision,
			})
		}
	}
	slices.SortFunc(snapshot.Candidates, func(left, right modelKeyRouteCandidate) int {
		if priority := cmp.Compare(right.Item.ChannelPriority, left.Item.ChannelPriority); priority != 0 {
			return priority
		}
		if weight := cmp.Compare(right.Weight, left.Weight); weight != 0 {
			return weight
		}
		if channelID := cmp.Compare(left.Item.ChannelID, right.Item.ChannelID); channelID != 0 {
			return channelID
		}
		return cmp.Compare(left.Item.KeyIndex, right.Item.KeyIndex)
	})
	return snapshot, nil
}

func buildModelKeyRouteOrder(snapshot modelKeyRouteSnapshot) (ModelKeyRouteOrder, error) {
	order := ModelKeyRouteOrder{
		Model: snapshot.Model, Group: snapshot.Group, Items: make([]ModelKeyRouteItem, 0, len(snapshot.Candidates)),
	}
	rows := snapshot.AllGroups
	if len(rows) > 0 {
		order.CustomScope = "all"
	}
	if len(snapshot.GroupRows) > 0 {
		rows = snapshot.GroupRows
		order.CustomScope = "group"
	}
	order.Custom = len(rows) > 0
	hidden := make(map[int]bool, len(snapshot.Visibility))
	for _, channel := range snapshot.Visibility {
		hidden[channel.ID] = channel.Hidden
	}
	byID := make(map[int64]ModelKeyRouteItem, len(snapshot.Candidates))
	for _, candidate := range snapshot.Candidates {
		if !hidden[candidate.Item.ChannelID] {
			byID[candidate.Item.EntryID] = candidate.Item
		}
	}
	seen := make(map[int64]struct{}, len(rows))
	for _, row := range rows {
		item, exists := byID[row.KeyEntryId]
		if !exists || item.ChannelID != row.ChannelId {
			continue
		}
		if _, duplicate := seen[item.EntryID]; duplicate {
			continue
		}
		seen[item.EntryID] = struct{}{}
		order.Items = append(order.Items, item)
	}
	for _, candidate := range snapshot.Candidates {
		if hidden[candidate.Item.ChannelID] {
			continue
		}
		if _, exists := seen[candidate.Item.EntryID]; exists {
			continue
		}
		item := candidate.Item
		item.New = order.Custom
		order.Items = append(order.Items, item)
	}
	encoded, err := common.Marshal(snapshot)
	if err != nil {
		return ModelKeyRouteOrder{}, err
	}
	order.Revision = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return order, nil
}

func GetModelKeyRouteOrder(modelName, group string) (ModelKeyRouteOrder, error) {
	var result ModelKeyRouteOrder
	err := DB.Transaction(func(tx *gorm.DB) error {
		snapshot, err := readModelKeyRouteSnapshot(tx, modelName, group, false, false)
		if err != nil {
			return err
		}
		result, err = buildModelKeyRouteOrder(snapshot)
		return err
	})
	return result, err
}

func SaveModelKeyRouteOrder(modelName, group, revision string, entryIDs []int64) (ModelKeyRouteOrder, error) {
	return mutateModelKeyRouteOrder(modelName, group, revision, entryIDs, false)
}

func ResetModelKeyRouteOrder(modelName, group, revision string) (ModelKeyRouteOrder, error) {
	return mutateModelKeyRouteOrder(modelName, group, revision, nil, true)
}

func mutateModelKeyRouteOrder(modelName, group, revision string, entryIDs []int64, reset bool) (ModelKeyRouteOrder, error) {
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()

	var result ModelKeyRouteOrder
	var published []KeyRouteRef
	err := DB.Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			// Acquire the writer lock before reading a revision, including for
			// caller-supplied SQLite DSNs using deferred transactions.
			if err := tx.Model(&Channel{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		snapshot, err := readModelKeyRouteSnapshot(tx, modelName, group, true, false)
		if err != nil {
			return err
		}
		current, err := buildModelKeyRouteOrder(snapshot)
		if err != nil {
			return err
		}
		if revision == "" || revision != current.Revision {
			return ErrModelKeyRouteConflict
		}
		hidden := make(map[int]bool, len(snapshot.Visibility))
		for _, channel := range snapshot.Visibility {
			hidden[channel.ID] = channel.Hidden
		}
		targetRows := snapshot.AllGroups
		if group != "" {
			targetRows = snapshot.GroupRows
		}
		rows := make([]ModelKeyRoute, 0, len(snapshot.Candidates)+len(targetRows))
		scopeKey := modelChannelPriorityScopeKey(snapshot.Model, group)
		if reset {
			for _, row := range targetRows {
				if hidden[row.ChannelId] {
					rows = append(rows, row)
				}
			}
		} else {
			if len(entryIDs) != len(current.Items) {
				return ErrModelKeyRouteInvalid
			}
			visible := make(map[int64]int, len(current.Items))
			for _, item := range current.Items {
				visible[item.EntryID] = item.ChannelID
			}
			for _, entryID := range entryIDs {
				if _, exists := visible[entryID]; !exists {
					return ErrModelKeyRouteInvalid
				}
				delete(visible, entryID)
			}
			candidates := make(map[int64]int, len(snapshot.Candidates))
			for _, candidate := range snapshot.Candidates {
				candidates[candidate.Item.EntryID] = candidate.Item.ChannelID
			}
			baseRows := targetRows
			if group != "" && len(baseRows) == 0 {
				baseRows = snapshot.AllGroups
			}
			seen := make(map[int64]struct{}, len(baseRows))
			nextPosition := 0
			for _, row := range baseRows {
				nextPosition = max(nextPosition, row.Position+1)
				if !hidden[row.ChannelId] && candidates[row.KeyEntryId] != row.ChannelId {
					continue
				}
				row.ScopeKey, row.GroupName = scopeKey, group
				rows = append(rows, row)
				seen[row.KeyEntryId] = struct{}{}
			}
			for _, candidate := range snapshot.Candidates {
				item := candidate.Item
				if _, exists := seen[item.EntryID]; exists {
					continue
				}
				rows = append(rows, ModelKeyRoute{ScopeKey: scopeKey, Model: snapshot.Model, GroupName: group,
					KeyEntryId: item.EntryID, ChannelId: item.ChannelID, Position: nextPosition, UpdatedAt: common.GetTimestamp()})
				nextPosition++
			}
			position := 0
			for i := range rows {
				if hidden[rows[i].ChannelId] {
					continue
				}
				entryID := entryIDs[position]
				rows[i].KeyEntryId, rows[i].ChannelId = entryID, candidates[entryID]
				rows[i].UpdatedAt = common.GetTimestamp()
				position++
			}
		}
		hiddenIDs := make([]int, 0)
		for _, channel := range snapshot.Visibility {
			if channel.Hidden {
				hiddenIDs = append(hiddenIDs, channel.ID)
			}
		}
		deletion := tx.Where("scope_key = ?", scopeKey)
		if len(hiddenIDs) > 0 {
			deletion = deletion.Where("channel_id NOT IN ?", hiddenIDs)
		}
		if err := deletion.Delete(&ModelKeyRoute{}).Error; err != nil {
			return err
		}
		existingHidden := make(map[int64]struct{}, len(targetRows))
		for _, row := range targetRows {
			if hidden[row.ChannelId] {
				existingHidden[row.KeyEntryId] = struct{}{}
			}
		}
		inserts := make([]ModelKeyRoute, 0, len(rows))
		for _, row := range rows {
			if _, exists := existingHidden[row.KeyEntryId]; !exists {
				inserts = append(inserts, row)
			}
		}
		for chunk := range slices.Chunk(inserts, 50) {
			if err := tx.Create(&chunk).Error; err != nil {
				return err
			}
		}
		slices.SortFunc(rows, func(left, right ModelKeyRoute) int {
			if position := cmp.Compare(left.Position, right.Position); position != 0 {
				return position
			}
			return cmp.Compare(left.KeyEntryId, right.KeyEntryId)
		})
		for _, row := range rows {
			published = append(published, KeyRouteRef{ChannelID: row.ChannelId, EntryID: row.KeyEntryId})
		}
		// Clearing the last persisted-only scope is valid even after its last
		// ability disappeared. Only this post-mutation read accepts no scope.
		snapshot, err = readModelKeyRouteSnapshot(tx, modelName, group, true, true)
		if err != nil {
			return err
		}
		result, err = buildModelKeyRouteOrder(snapshot)
		return err
	})
	if err != nil {
		return ModelKeyRouteOrder{}, err
	}
	replaceModelKeyRouteScopeIndex(result.Model, group, published)
	BumpSyncTopic(SyncTopicChannels)
	return result, nil
}

func replaceModelKeyRouteScopeIndex(modelName, group string, refs []KeyRouteRef) {
	channelSyncLock.Lock()
	defer channelSyncLock.Unlock()
	if modelKeyRouteIndex == nil {
		modelKeyRouteIndex = make(map[string]map[string][]KeyRouteRef)
	}
	if modelKeyRouteIndex[modelName] == nil {
		modelKeyRouteIndex[modelName] = make(map[string][]KeyRouteRef)
	}
	if len(refs) == 0 {
		delete(modelKeyRouteIndex[modelName], group)
	} else {
		modelKeyRouteIndex[modelName][group] = slices.Clone(refs)
	}
	if len(modelKeyRouteIndex[modelName]) == 0 {
		delete(modelKeyRouteIndex, modelName)
	}
	BumpChannelCacheGeneration()
}

func pruneModelKeyRouteTx(tx *gorm.DB, channelIDs []int) error {
	if len(channelIDs) == 0 {
		return nil
	}
	return tx.Where("channel_id IN ?", channelIDs).Delete(&ModelKeyRoute{}).Error
}

// The caller holds channelPublicationLock across deletion and publication.
func publishModelKeyRouteDeletion(channelIDs []int) {
	if len(channelIDs) == 0 {
		return
	}
	channelSyncLock.Lock()
	defer channelSyncLock.Unlock()
	for modelName, groups := range modelKeyRouteIndex {
		for group, refs := range groups {
			remaining := make([]KeyRouteRef, 0, len(refs))
			for _, ref := range refs {
				if !slices.Contains(channelIDs, ref.ChannelID) {
					remaining = append(remaining, ref)
				}
			}
			if len(remaining) == 0 {
				delete(groups, group)
			} else {
				groups[group] = remaining
			}
		}
		if len(groups) == 0 {
			delete(modelKeyRouteIndex, modelName)
		}
	}
	BumpChannelCacheGeneration()
}
