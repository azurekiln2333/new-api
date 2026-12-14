package model

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

var (
	ErrModelPriorityConflict  = errors.New("Model priorities changed. Refresh and try again.")
	ErrModelPriorityInvalid   = errors.New("Invalid model priority move")
	modelChannelPriorityIndex map[string]map[string]map[int]int64
)

// ModelChannelPriority stores one explicit channel priority in an exact
// model/group scope. ScopeKey is the key used for all database predicates.
type ModelChannelPriority struct {
	ScopeKey  string `json:"scope_key" gorm:"type:char(64);primaryKey"`
	Model     string `json:"model" gorm:"type:varchar(255);not null"`
	GroupName string `json:"group_name" gorm:"type:varchar(64);not null"`
	ChannelId int    `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Priority  int64  `json:"priority" gorm:"type:bigint;not null"`
	UpdatedAt int64  `json:"updated_at" gorm:"type:bigint;autoCreateTime:false;autoUpdateTime:false"`
}

type ModelChannelPriorityItem struct {
	ID                int    `json:"id"`
	Name              string `json:"name"`
	Type              int    `json:"type"`
	Status            int    `json:"status"`
	Weight            uint   `json:"weight"`
	ChannelPriority   int64  `json:"channel_priority"`
	AllGroupsPriority *int64 `json:"all_groups_priority"`
	GroupPriority     *int64 `json:"group_priority"`
	EffectivePriority int64  `json:"effective_priority"`
	Source            string `json:"source"`
}

type ModelChannelPriorityChange struct {
	ID       int    `json:"id"`
	Previous *int64 `json:"previous"`
	Priority *int64 `json:"priority"`
}

type ModelChannelPriorityOrder struct {
	Model    string                       `json:"model"`
	Group    string                       `json:"group"`
	Revision string                       `json:"revision"`
	Items    []ModelChannelPriorityItem   `json:"items"`
	Changes  []ModelChannelPriorityChange `json:"changes"`
}

type ModelChannelPriorityMove struct {
	Model    string                       `json:"model"`
	Group    string                       `json:"group"`
	Revision string                       `json:"revision"`
	ID       int                          `json:"id"`
	TargetID int                          `json:"target_id"`
	Position string                       `json:"position"`
	Preview  bool                         `json:"preview"`
	Restore  []ModelChannelPriorityChange `json:"restore,omitempty"`
}

type ModelChannelPriorityModel struct {
	Model          string   `json:"model"`
	ChannelCount   int      `json:"channel_count"`
	Groups         []string `json:"groups"`
	OverrideScopes []string `json:"override_scopes"`
	// VendorID is the model's catalog vendor (0 when the model has no metadata),
	// so the routing page can filter cards by supplier through the ordinary
	// metadata model list and its vendors query.
	VendorID int `json:"vendor_id"`
}

// modelChannelPriorityScopeKey hashes the exact model/group bytes with an
// unsigned 64-bit big-endian byte length before each component.
func modelChannelPriorityScopeKey(modelName, group string) string {
	hash := sha256.New()
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(modelName)))
	_, _ = hash.Write(length[:])
	_, _ = hash.Write([]byte(modelName))
	binary.BigEndian.PutUint64(length[:], uint64(len(group)))
	_, _ = hash.Write(length[:])
	_, _ = hash.Write([]byte(group))
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// loadModelChannelPriorityIndex loads the complete exact-spelling routing index.
func loadModelChannelPriorityIndex() (map[string]map[string]map[int]int64, error) {
	index := make(map[string]map[string]map[int]int64)
	var rows []ModelChannelPriority
	if err := DB.Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.ScopeKey != modelChannelPriorityScopeKey(row.Model, row.GroupName) {
			return nil, errors.New("invalid model channel priority scope digest")
		}
		if row.Priority < -maxSortablePriority || row.Priority > maxSortablePriority {
			return nil, ErrChannelPriorityRange
		}
		if index[row.Model] == nil {
			index[row.Model] = make(map[string]map[int]int64)
		}
		if index[row.Model][row.GroupName] == nil {
			index[row.Model][row.GroupName] = make(map[int]int64)
		}
		index[row.Model][row.GroupName][row.ChannelId] = row.Priority
	}
	return index, nil
}

// effectiveChannelPriorityLocked resolves overrides while channelSyncLock is held.
func effectiveChannelPriorityLocked(group, routedModel string, ch *Channel) int64 {
	if ch == nil {
		return 0
	}
	if priorities := modelChannelPriorityIndex[routedModel]; priorities != nil {
		if groupPriorities := priorities[group]; groupPriorities != nil {
			if priority, ok := groupPriorities[ch.Id]; ok {
				return priority
			}
		}
		if allGroupPriorities := priorities[""]; allGroupPriorities != nil {
			if priority, ok := allGroupPriorities[ch.Id]; ok {
				return priority
			}
		}
	}
	return ch.GetPriority()
}

// loadModelChannelPriorityOverrides returns resolved explicit values for DB routing.
func loadModelChannelPriorityOverrides(modelName, group string) (map[int]int64, error) {
	allGroups, groupOverrides, err := loadModelChannelPriorityScopeRows(DB, modelName, group, false)
	if err != nil {
		return nil, err
	}
	resolved := make(map[int]int64, len(allGroups)+len(groupOverrides))
	for id, priority := range allGroups {
		resolved[id] = priority
	}
	for id, priority := range groupOverrides {
		resolved[id] = priority
	}
	return resolved, nil
}

// modelChannelPriorityScopeBatch caps how many scope digests one statement
// carries, so a large group cannot exceed a dialect's statement variable limit.
const modelChannelPriorityScopeBatch = 200

// loadModelChannelPriorityScopes is the batch form of
// loadModelChannelPriorityScopeRows: one round trip resolves the explicit
// all-groups and exact-group priorities of many models, so a listing never
// issues one priority query per model/channel pair.
func loadModelChannelPriorityScopes(db *gorm.DB, group string, modelNames []string, locking bool) (modelChannelPriorityScopes, error) {
	// The zero value resolves every pair to the channel priority.
	scopes := modelChannelPriorityScopes{}
	if len(modelNames) == 0 {
		return scopes, nil
	}
	// The digest is the only predicate; the display values are re-validated in
	// Go. requested maps each exact key back to the model it was built for, so a
	// row can never be attributed to another model's scope.
	requested := make(map[string]string, len(modelNames)*2)
	for _, modelName := range modelNames {
		requested[modelChannelPriorityScopeKey(modelName, "")] = modelName
		if group != "" {
			requested[modelChannelPriorityScopeKey(modelName, group)] = modelName
		}
	}
	keys := make([]string, 0, len(requested))
	for key := range requested {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	// Bound the predicate width: a large group must not build an unbounded IN
	// list (SQLite limits statement variables, PostgreSQL caps parameters). The
	// number of statements stays constant for a given input size and does not
	// grow with each channel/model pair.
	for start := 0; start < len(keys); start += modelChannelPriorityScopeBatch {
		end := min(start+modelChannelPriorityScopeBatch, len(keys))
		query := db.Where("scope_key IN ?", keys[start:end])
		if locking {
			query = lockForUpdate(query)
		}
		var rows []ModelChannelPriority
		if err := query.Find(&rows).Error; err != nil {
			return modelChannelPriorityScopes{}, err
		}
		for _, row := range rows {
			modelName, ok := requested[row.ScopeKey]
			if !ok || row.Model != modelName || row.ScopeKey != modelChannelPriorityScopeKey(row.Model, row.GroupName) {
				continue
			}
			if row.Priority < -maxSortablePriority || row.Priority > maxSortablePriority {
				return modelChannelPriorityScopes{}, ErrChannelPriorityRange
			}
			if row.GroupName == "" {
				if scopes.allGroups == nil {
					scopes.allGroups = make(map[string]map[int]int64, len(modelNames))
				}
				if scopes.allGroups[row.Model] == nil {
					scopes.allGroups[row.Model] = make(map[int]int64)
				}
				scopes.allGroups[row.Model][row.ChannelId] = row.Priority
				continue
			}
			if row.GroupName != group {
				continue
			}
			if scopes.groupOverrides == nil {
				scopes.groupOverrides = make(map[string]map[int]int64, len(modelNames))
			}
			if scopes.groupOverrides[row.Model] == nil {
				scopes.groupOverrides[row.Model] = make(map[int]int64)
			}
			scopes.groupOverrides[row.Model][row.ChannelId] = row.Priority
		}
	}
	return scopes, nil
}

// modelChannelPriorityScopes holds the preloaded exact-spelling overrides of
// many models. A nil map means "no explicit row", i.e. the channel priority.
type modelChannelPriorityScopes struct {
	allGroups      map[string]map[int]int64
	groupOverrides map[string]map[int]int64
}

// effective resolves the documented override order for one channel: an exact
// group override wins, then an all-groups override, then the channel priority.
func (scopes modelChannelPriorityScopes) effective(group string, channel *Channel, modelName string) int64 {
	if channel == nil {
		return 0
	}
	if priority, ok := scopes.groupOverrides[modelName][channel.Id]; ok {
		return priority
	}
	if priority, ok := scopes.allGroups[modelName][channel.Id]; ok {
		return priority
	}
	return channel.GetPriority()
}

// loadModelChannelPriorityScopeRows reads rows by digest and validates their
// exact display values in Go. Mutations request a locking current read.
func loadModelChannelPriorityScopeRows(db *gorm.DB, modelName, group string, locking bool) (map[int]int64, map[int]int64, error) {
	allGroups := make(map[int]int64)
	groupOverrides := make(map[int]int64)
	keys := []string{modelChannelPriorityScopeKey(modelName, "")}
	if group != "" {
		keys = append(keys, modelChannelPriorityScopeKey(modelName, group))
	}
	query := db.Where("scope_key IN ?", keys)
	if locking {
		query = lockForUpdate(query)
	}
	var rows []ModelChannelPriority
	if err := query.Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		if row.Model != modelName || row.ScopeKey != modelChannelPriorityScopeKey(row.Model, row.GroupName) {
			continue
		}
		if row.Priority < -maxSortablePriority || row.Priority > maxSortablePriority {
			return nil, nil, ErrChannelPriorityRange
		}
		if row.GroupName == "" {
			allGroups[row.ChannelId] = row.Priority
		} else if group != "" && row.GroupName == group && row.ScopeKey == modelChannelPriorityScopeKey(modelName, group) {
			groupOverrides[row.ChannelId] = row.Priority
		}
	}
	return allGroups, groupOverrides, nil
}

// routingCatalogSources intersects current channel lists with enabled public
// allocations. Abilities deliberately outlive temporary Key disablement.
func routingCatalogSources(tx *gorm.DB) (map[int]map[string]bool, error) {
	var channels []*Channel
	ctx := tx.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = WithBatchedChannelKeyEntries(ctx)
	if err := tx.WithContext(ctx).Select("id", "models", "model_mapping", "channel_info").
		Where("status = ? AND (hidden = ? OR hidden IS NULL)", common.ChannelStatusEnabled, false).
		Find(&channels).Error; err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(channels))
	for _, channel := range channels {
		if channel.ChannelInfo.KeyEntryRevision != 0 {
			ids = append(ids, channel.Id)
		}
	}
	// Only scope and mapping data are needed. Do not load credentials.
	byChannel := make(map[int][]ChannelKeyEntry)
	for chunk := range slices.Chunk(ids, channelKeyEntryProjectionChunk) {
		var entries []ChannelKeyEntry
		if err := tx.Select("id", "channel_id", "position", "status", "scope_mode", "models", "model_mapping", "model_mapping_mode").
			Where("channel_id IN ? AND retired_at = 0 AND bound_user_id = 0 AND status = ?", chunk, common.ChannelStatusEnabled).
			Order("channel_id, position, id").Find(&entries).Error; err != nil {
			return nil, err
		}
		for _, entry := range entries {
			byChannel[entry.ChannelId] = append(byChannel[entry.ChannelId], entry)
		}
	}
	sources := make(map[int]map[string]bool, len(channels))
	for _, channel := range channels {
		var indexes []int
		if channel.ChannelInfo.KeyEntryRevision != 0 {
			entries := byChannel[channel.Id]
			if err := channel.applyKeyEntryProjection(entries); err != nil {
				return nil, err
			}
			for i := range entries {
				indexes = append(indexes, i)
			}
		} else {
			// Pre-migration channels keep their Key configuration in channel_info.
			count := 1
			if channel.ChannelInfo.IsMultiKey {
				count = channel.ChannelInfo.MultiKeySize
			}
			for i := range count {
				if channel.keyEnabled(i) && channel.ChannelInfo.MultiKeyUsers[i] == 0 {
					indexes = append(indexes, i)
				}
			}
		}
		models := channel.modelsServedByKeys(indexes, channel.GetModels())
		sources[channel.Id] = make(map[string]bool, len(models))
		for _, name := range models {
			sources[channel.Id][name] = true
		}
	}
	return sources, nil
}

// GetModelChannelPriorityModels returns the abilities-derived management catalog.
// Group labels reflect current configuration without changing saved routing data.
func GetModelChannelPriorityModels() ([]ModelChannelPriorityModel, error) {
	configuredGroups := ratio_setting.GetGroupRatioCopy()
	var result []ModelChannelPriorityModel
	err := DB.Transaction(func(tx *gorm.DB) error {
		sources, err := routingCatalogSources(tx)
		if err != nil {
			return err
		}
		var abilities []Ability
		visibleChannels := tx.Model(&Channel{}).Select("id").Where("hidden = ? OR hidden IS NULL", false)
		if err := tx.Where("enabled = ? AND channel_id IN (?)", true, visibleChannels).Find(&abilities).Error; err != nil {
			return err
		}
		channelIDs := make(map[string]map[int]struct{})
		groups := make(map[string]map[string]struct{})
		for _, ability := range abilities {
			if !sources[ability.ChannelId][ability.Model] {
				continue
			}
			if channelIDs[ability.Model] == nil {
				channelIDs[ability.Model] = make(map[int]struct{})
				groups[ability.Model] = make(map[string]struct{})
			}
			channelIDs[ability.Model][ability.ChannelId] = struct{}{}
			if _, configured := configuredGroups[ability.Group]; configured && ability.Group != "" && ability.Group != "auto" {
				groups[ability.Model][ability.Group] = struct{}{}
			}
		}
		var overrides []ModelChannelPriority
		if err := tx.Where("channel_id IN (?)", visibleChannels).Find(&overrides).Error; err != nil {
			return err
		}
		// Resolve supplier assignments with the catalog's metadata rule precedence.
		// Metadata never adds models to this abilities-derived routing catalog.
		var metadata []Model
		if err := tx.Model(&Model{}).Select("model_name", "vendor_id", "name_rule").Find(&metadata).Error; err != nil {
			return err
		}
		scopes := make(map[string]map[string]struct{})
		for _, override := range overrides {
			if override.ScopeKey != modelChannelPriorityScopeKey(override.Model, override.GroupName) {
				continue
			}
			if _, exists := channelIDs[override.Model]; !exists {
				continue
			}
			if override.GroupName != "" {
				if _, configured := configuredGroups[override.GroupName]; !configured || override.GroupName == "auto" {
					continue
				}
			}
			if scopes[override.Model] == nil {
				scopes[override.Model] = make(map[string]struct{})
			}
			scopes[override.Model][override.GroupName] = struct{}{}
		}
		modelNames := make([]string, 0, len(channelIDs))
		for modelName := range channelIDs {
			modelNames = append(modelNames, modelName)
		}
		slices.Sort(modelNames)
		resolvedMetadata := resolveModelMetadata(metadata, modelNames)
		result = make([]ModelChannelPriorityModel, 0, len(modelNames))
		for _, modelName := range modelNames {
			modelGroups := make([]string, 0, len(groups[modelName]))
			for groupName := range groups[modelName] {
				modelGroups = append(modelGroups, groupName)
			}
			slices.Sort(modelGroups)
			modelScopes := make([]string, 0, len(scopes[modelName]))
			for groupName := range scopes[modelName] {
				modelScopes = append(modelScopes, groupName)
			}
			slices.Sort(modelScopes)
			vendorID := 0
			if item := resolvedMetadata[modelName]; item != nil && item.VendorID > 0 {
				vendorID = item.VendorID
			}
			result = append(result, ModelChannelPriorityModel{
				Model: modelName, ChannelCount: len(channelIDs[modelName]), Groups: modelGroups, OverrideScopes: modelScopes,
				VendorID: vendorID,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		result = []ModelChannelPriorityModel{}
	}
	return result, nil
}

// modelChannelVisibility is console revision state, never relay eligibility.
// Its epoch is isolated from unrelated balance/status metadata.
type modelChannelVisibility struct {
	ID       int   `json:"id"`
	Hidden   bool  `json:"hidden"`
	Revision int64 `json:"revision"`
}

func modelChannelVisibilityFor(channel *Channel) (modelChannelVisibility, error) {
	state := modelChannelVisibility{ID: channel.Id, Hidden: channel.Hidden}
	if channel.OtherInfo == "" {
		return state, nil
	}
	var info struct {
		Revision string `json:"visibility_revision"`
	}
	if err := common.UnmarshalJsonStr(channel.OtherInfo, &info); err != nil {
		return state, err
	}
	if info.Revision == "" {
		return state, nil
	}
	value, err := strconv.ParseInt(info.Revision, 10, 64)
	if err != nil || value <= 0 || strconv.FormatInt(value, 10) != info.Revision {
		return state, ErrModelPriorityConflict
	}
	state.Revision = value
	return state, nil
}

type modelChannelPriorityRevisionRow struct {
	Visibility      modelChannelVisibility `json:"visibility"`
	ID              int                    `json:"id"`
	ChannelPriority *int64                 `json:"channel_priority"`
	AllGroups       *int64                 `json:"all_groups_priority"`
	Group           *int64                 `json:"group_priority"`
}

type modelChannelPriorityRevisionScopeRow struct {
	ID       int   `json:"id"`
	Priority int64 `json:"priority"`
}

type modelChannelPriorityRevisionData struct {
	Model        string                                 `json:"model"`
	Group        string                                 `json:"group"`
	CandidateIDs []int                                  `json:"candidate_ids"`
	Rows         []modelChannelPriorityRevisionRow      `json:"rows"`
	AllGroups    []modelChannelPriorityRevisionScopeRow `json:"all_groups"`
	GroupRows    []modelChannelPriorityRevisionScopeRow `json:"group_rows"`
}

func modelChannelPriorityRevision(modelName, group string, channels []*Channel, allGroups, groupOverrides map[int]int64, candidateIDs []int) (string, error) {
	data := modelChannelPriorityRevisionData{
		Model: modelName, Group: group, CandidateIDs: candidateIDs,
		Rows: make([]modelChannelPriorityRevisionRow, 0, len(channels)),
	}
	for _, channel := range channels {
		if channel.GetPriority() < -maxSortablePriority || channel.GetPriority() > maxSortablePriority {
			return "", ErrChannelPriorityRange
		}
		visibility, err := modelChannelVisibilityFor(channel)
		if err != nil {
			return "", err
		}
		row := modelChannelPriorityRevisionRow{ID: channel.Id, Visibility: visibility, ChannelPriority: cloneInt64Pointer(channel.Priority)}
		if value, ok := allGroups[channel.Id]; ok {
			if value < -maxSortablePriority || value > maxSortablePriority {
				return "", ErrChannelPriorityRange
			}
			row.AllGroups = int64Pointer(value)
		}
		if group != "" {
			if value, ok := groupOverrides[channel.Id]; ok {
				if value < -maxSortablePriority || value > maxSortablePriority {
					return "", ErrChannelPriorityRange
				}
				row.Group = int64Pointer(value)
			}
		}
		data.Rows = append(data.Rows, row)
	}
	for index, scope := range []map[int]int64{allGroups, groupOverrides} {
		ids := make([]int, 0, len(scope))
		for id := range scope {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		rows := make([]modelChannelPriorityRevisionScopeRow, 0, len(ids))
		for _, id := range ids {
			priority := scope[id]
			if priority < -maxSortablePriority || priority > maxSortablePriority {
				return "", ErrChannelPriorityRange
			}
			rows = append(rows, modelChannelPriorityRevisionScopeRow{ID: id, Priority: priority})
		}
		if index == 0 {
			data.AllGroups = rows
		} else {
			data.GroupRows = rows
		}
	}
	encoded, err := common.Marshal(data)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

func cloneInt64Pointer(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func int64Pointer(value int64) *int64 { return &value }

// modelChannelPriorityCandidates discovers a scope's candidate IDs. MySQL
// collation matches are filtered by exact Go string before IDs are accepted.
func modelChannelPriorityCandidates(db *gorm.DB, modelName, group string) ([]int, error) {
	if modelName == "" || group == "auto" {
		return nil, ErrModelPriorityInvalid
	}
	query := db.Model(&Ability{}).Where("model = ?", modelName)
	if group != "" {
		query = query.Where(commonGroupCol+" = ?", group)
	}
	var abilities []Ability
	if err := query.Find(&abilities).Error; err != nil {
		return nil, err
	}
	ids := make(map[int]struct{})
	groupExists := group == ""
	for _, ability := range abilities {
		if ability.Model != modelName || (group != "" && ability.Group != group) {
			continue
		}
		if ability.Group == group {
			groupExists = true
		}
		ids[ability.ChannelId] = struct{}{}
	}
	if len(ids) == 0 {
		// Preserve exact persisted scopes for inspection/reset after candidates
		// disappear, without accepting arbitrary unknown model/group pairs.
		exists, err := hasExactPersistedModelChannelPriorityScope(db, modelName, group)
		if err != nil {
			return nil, err
		}
		if exists {
			return []int{}, nil
		}
		return nil, ErrModelPriorityInvalid
	}
	if !groupExists {
		return nil, ErrModelPriorityInvalid
	}
	result := make([]int, 0, len(ids))
	for id := range ids {
		result = append(result, id)
	}
	slices.Sort(result)
	return result, nil
}

func hasExactPersistedModelChannelPriorityScope(db *gorm.DB, modelName, group string) (bool, error) {
	var rows []ModelChannelPriority
	if err := db.Where("scope_key = ?", modelChannelPriorityScopeKey(modelName, group)).Find(&rows).Error; err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.Model == modelName && row.GroupName == group && row.ScopeKey == modelChannelPriorityScopeKey(row.Model, row.GroupName) {
			return true, nil
		}
	}
	return false, nil
}

func loadModelChannelPriorityChannels(db *gorm.DB, ids []int, locking bool) ([]*Channel, error) {
	channels := make([]*Channel, 0, len(ids))
	if len(ids) == 0 {
		return channels, nil
	}
	query := db.Model(&Channel{}).
		Select("id", "name", "type", "status", "hidden", "other_info", "weight", "priority").
		Where("id IN ?", ids).Order("id")
	if locking {
		query = lockForUpdate(query)
	}
	if err := query.Find(&channels).Error; err != nil {
		return nil, err
	}
	return channels, nil
}

func buildModelChannelPriorityOrder(modelName, group string, channels []*Channel, allGroups, groupOverrides map[int]int64, changes []ModelChannelPriorityChange, candidateIDs []int) (ModelChannelPriorityOrder, error) {
	order := ModelChannelPriorityOrder{
		Model: modelName, Group: group,
		Items:   make([]ModelChannelPriorityItem, 0, len(channels)),
		Changes: append([]ModelChannelPriorityChange{}, changes...),
	}
	for _, channel := range channels {
		if channel.Hidden || !slices.Contains(candidateIDs, channel.Id) {
			continue
		}
		if channel.GetPriority() < -maxSortablePriority || channel.GetPriority() > maxSortablePriority {
			return ModelChannelPriorityOrder{}, ErrChannelPriorityRange
		}
		item := ModelChannelPriorityItem{
			ID: channel.Id, Name: channel.Name, Type: channel.Type, Status: channel.Status,
			ChannelPriority: channel.GetPriority(), EffectivePriority: channel.GetPriority(), Source: "channel",
		}
		if channel.Weight != nil {
			item.Weight = *channel.Weight
		}
		if value, ok := allGroups[channel.Id]; ok {
			item.AllGroupsPriority = int64Pointer(value)
		}
		if group != "" {
			if value, ok := groupOverrides[channel.Id]; ok {
				item.GroupPriority = int64Pointer(value)
				item.EffectivePriority = value
				item.Source = "group"
			}
		}
		if item.Source == "channel" && item.AllGroupsPriority != nil {
			item.EffectivePriority = *item.AllGroupsPriority
			item.Source = "all_groups"
		}
		if item.AllGroupsPriority != nil && (*item.AllGroupsPriority < -maxSortablePriority || *item.AllGroupsPriority > maxSortablePriority) {
			return ModelChannelPriorityOrder{}, ErrChannelPriorityRange
		}
		if item.GroupPriority != nil && (*item.GroupPriority < -maxSortablePriority || *item.GroupPriority > maxSortablePriority) {
			return ModelChannelPriorityOrder{}, ErrChannelPriorityRange
		}
		order.Items = append(order.Items, item)
	}
	slices.SortFunc(order.Items, func(left, right ModelChannelPriorityItem) int {
		if left.EffectivePriority > right.EffectivePriority {
			return -1
		}
		if left.EffectivePriority < right.EffectivePriority {
			return 1
		}
		return left.ID - right.ID
	})
	var err error
	order.Revision, err = modelChannelPriorityRevision(modelName, group, channels, allGroups, groupOverrides, candidateIDs)
	return order, err
}

// readModelChannelPriorityOrder discovers IDs before acquiring deterministic
// channel locks. Mutations then current-read override rows after channel locks.
func readModelChannelPriorityOrder(db *gorm.DB, modelName, group string, locking bool) (ModelChannelPriorityOrder, []int, []*Channel, map[int]int64, map[int]int64, error) {
	ids, err := modelChannelPriorityCandidates(db, modelName, group)
	if err != nil {
		return ModelChannelPriorityOrder{}, nil, nil, nil, nil, err
	}
	discoveredAll, discoveredGroup, err := loadModelChannelPriorityScopeRows(db, modelName, group, false)
	if err != nil {
		return ModelChannelPriorityOrder{}, nil, nil, nil, nil, err
	}
	ownerIDs := slices.Clone(ids)
	for _, scope := range []map[int]int64{discoveredAll, discoveredGroup} {
		for id := range scope {
			ownerIDs = append(ownerIDs, id)
		}
	}
	slices.Sort(ownerIDs)
	ownerIDs = slices.Compact(ownerIDs)
	channels, err := loadModelChannelPriorityChannels(db, ownerIDs, locking)
	if err != nil {
		return ModelChannelPriorityOrder{}, nil, nil, nil, nil, err
	}
	for _, id := range ids {
		if !slices.ContainsFunc(channels, func(channel *Channel) bool { return channel.Id == id }) {
			return ModelChannelPriorityOrder{}, nil, nil, nil, nil, ErrModelPriorityConflict
		}
	}
	if locking {
		query := lockForUpdate(db.Model(&Ability{}).Where("model = ?", modelName))
		if group != "" {
			query = query.Where(commonGroupCol+" = ?", group)
		}
		var abilities []Ability
		if err := query.Order("channel_id").Find(&abilities).Error; err != nil {
			return ModelChannelPriorityOrder{}, nil, nil, nil, nil, err
		}
		currentIDs := make([]int, 0, len(abilities))
		for _, ability := range abilities {
			if ability.Model == modelName && (group == "" || ability.Group == group) {
				currentIDs = append(currentIDs, ability.ChannelId)
			}
		}
		slices.Sort(currentIDs)
		currentIDs = slices.Compact(currentIDs)
		if !slices.Equal(ids, currentIDs) {
			return ModelChannelPriorityOrder{}, nil, nil, nil, nil, ErrModelPriorityConflict
		}
	}
	allGroups, groupOverrides, err := loadModelChannelPriorityScopeRows(db, modelName, group, locking)
	if err != nil {
		return ModelChannelPriorityOrder{}, nil, nil, nil, nil, err
	}
	if locking {
		for _, scope := range []map[int]int64{allGroups, groupOverrides} {
			for id := range scope {
				if !slices.Contains(ownerIDs, id) {
					return ModelChannelPriorityOrder{}, nil, nil, nil, nil, ErrModelPriorityConflict
				}
			}
		}
	}
	order, err := buildModelChannelPriorityOrder(modelName, group, channels, allGroups, groupOverrides, nil, ids)
	return order, ids, channels, allGroups, groupOverrides, err
}

// GetModelChannelPriorityOrder returns the current order for an exact scope.
func GetModelChannelPriorityOrder(modelName, group string) (ModelChannelPriorityOrder, error) {
	var order ModelChannelPriorityOrder
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		order, _, _, _, _, err = readModelChannelPriorityOrder(tx, modelName, group, false)
		return err
	})
	return order, err
}

func equalNullablePriority(left, right *int64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func scopeOverridePointer(group string, id int, allGroups, groupOverrides map[int]int64) *int64 {
	if group != "" {
		if value, ok := groupOverrides[id]; ok {
			return int64Pointer(value)
		}
		return nil
	}
	if value, ok := allGroups[id]; ok {
		return int64Pointer(value)
	}
	return nil
}

func writeModelChannelPriorityChanges(tx *gorm.DB, modelName, group string, changes []ModelChannelPriorityChange) error {
	if len(changes) == 0 {
		return nil
	}
	ids := make([]int, 0, len(changes))
	for _, change := range changes {
		ids = append(ids, change.ID)
	}
	scopeKey := modelChannelPriorityScopeKey(modelName, group)
	if err := tx.Where("scope_key = ? AND channel_id IN ?", scopeKey, ids).Delete(&ModelChannelPriority{}).Error; err != nil {
		return err
	}
	rows := make([]ModelChannelPriority, 0, len(changes))
	for _, change := range changes {
		if change.Priority == nil {
			continue
		}
		rows = append(rows, ModelChannelPriority{
			ScopeKey: scopeKey, Model: modelName, GroupName: group,
			ChannelId: change.ID, Priority: *change.Priority, UpdatedAt: common.GetTimestamp(),
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.Create(&rows).Error
}

func replaceModelChannelPriorityScopeIndex(modelName, group string, priorities map[int]int64) {
	channelSyncLock.Lock()
	if modelChannelPriorityIndex == nil {
		modelChannelPriorityIndex = make(map[string]map[string]map[int]int64)
	}
	if modelChannelPriorityIndex[modelName] == nil {
		modelChannelPriorityIndex[modelName] = make(map[string]map[int]int64)
	}
	if len(priorities) == 0 {
		delete(modelChannelPriorityIndex[modelName], group)
	} else {
		copy := make(map[int]int64, len(priorities))
		for id, priority := range priorities {
			copy[id] = priority
		}
		modelChannelPriorityIndex[modelName][group] = copy
	}
	if len(modelChannelPriorityIndex[modelName]) == 0 {
		delete(modelChannelPriorityIndex, modelName)
	}
	BumpChannelCacheGeneration()
	channelSyncLock.Unlock()
}

// ReorderModelChannelPriority applies a move/preview or nullable-state restore.
func ReorderModelChannelPriority(move ModelChannelPriorityMove) (ModelChannelPriorityOrder, error) {
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()

	var result ModelChannelPriorityOrder
	var publishedScope map[int]int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		if !move.Preview && common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&Channel{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		current, ids, channels, allGroups, groupOverrides, err := readModelChannelPriorityOrder(tx, move.Model, move.Group, !move.Preview)
		if err != nil {
			return err
		}
		if move.Revision == "" || move.Revision != current.Revision {
			return ErrModelPriorityConflict
		}
		if len(current.Items) == 0 {
			return ErrModelPriorityInvalid
		}
		stored := allGroups
		if move.Group != "" {
			stored = groupOverrides
		}
		changes := make([]ModelChannelPriorityChange, 0, len(channels))
		if len(move.Restore) > 0 {
			if move.ID != 0 || move.TargetID != 0 || move.Position != "" {
				return ErrModelPriorityInvalid
			}
			candidateSet := make(map[int]struct{}, len(current.Items))
			for _, item := range current.Items {
				candidateSet[item.ID] = struct{}{}
			}
			seen := make(map[int]struct{}, len(move.Restore))
			for _, restore := range move.Restore {
				if _, ok := candidateSet[restore.ID]; !ok {
					return ErrModelPriorityInvalid
				}
				if _, duplicate := seen[restore.ID]; duplicate {
					return ErrModelPriorityInvalid
				}
				seen[restore.ID] = struct{}{}
				if restore.Priority != nil && (*restore.Priority < -maxSortablePriority || *restore.Priority > maxSortablePriority) {
					return ErrModelPriorityInvalid
				}
				var previous *int64
				if value, ok := stored[restore.ID]; ok {
					previous = int64Pointer(value)
				}
				if !equalNullablePriority(previous, restore.Previous) {
					return ErrModelPriorityConflict
				}
				if !equalNullablePriority(previous, restore.Priority) {
					changes = append(changes, ModelChannelPriorityChange{
						ID: restore.ID, Previous: previous, Priority: cloneInt64Pointer(restore.Priority),
					})
				}
			}
		} else {
			planningItems := make([]ChannelPriority, 0, len(current.Items))
			for _, item := range current.Items {
				value := item.EffectivePriority
				planningItems = append(planningItems, ChannelPriority{ID: item.ID, Priority: &value})
			}
			planned, err := planChannelPriorityMove(planningItems, ChannelPriorityMove{
				ID: move.ID, TargetID: move.TargetID, Position: move.Position,
			})
			if err != nil {
				if errors.Is(err, ErrChannelPriorityInvalid) {
					return ErrModelPriorityInvalid
				}
				return err
			}
			desired := make(map[int]int64, len(planningItems))
			for _, item := range planningItems {
				desired[item.ID] = *item.Priority
			}
			for _, change := range planned {
				if change.Priority != nil {
					desired[change.ID] = *change.Priority
				}
			}
			for _, item := range current.Items {
				previous := scopeOverridePointer(move.Group, item.ID, allGroups, groupOverrides)
				priority := desired[item.ID]
				if previous == nil || *previous != priority {
					changes = append(changes, ModelChannelPriorityChange{
						ID: item.ID, Previous: previous, Priority: int64Pointer(priority),
					})
				}
			}
		}
		resultChanges := make([]ModelChannelPriorityChange, len(changes))
		for i, change := range changes {
			resultChanges[i] = ModelChannelPriorityChange{
				ID: change.ID, Previous: cloneInt64Pointer(change.Previous), Priority: cloneInt64Pointer(change.Priority),
			}
		}
		if !move.Preview {
			if err := writeModelChannelPriorityChanges(tx, move.Model, move.Group, changes); err != nil {
				return err
			}
		}
		for _, change := range changes {
			if change.Priority == nil {
				delete(stored, change.ID)
			} else {
				stored[change.ID] = *change.Priority
			}
		}
		var allResult, groupResult map[int]int64
		if move.Group == "" {
			allResult, groupResult = stored, groupOverrides
		} else {
			allResult, groupResult = allGroups, stored
		}
		publishedScope = make(map[int]int64, len(stored))
		for id, priority := range stored {
			publishedScope[id] = priority
		}
		result, err = buildModelChannelPriorityOrder(move.Model, move.Group, channels, allResult, groupResult, resultChanges, ids)
		return err
	})
	if err != nil {
		return ModelChannelPriorityOrder{}, err
	}
	if !move.Preview {
		replaceModelChannelPriorityScopeIndex(move.Model, move.Group, publishedScope)
		BumpSyncTopic(SyncTopicChannels)
	}
	return result, nil
}

// ResetModelChannelPriority resets one exact scope after a revision check.
func ResetModelChannelPriority(modelName, group, revision string) (ModelChannelPriorityOrder, error) {
	channelPublicationLock.Lock()
	defer channelPublicationLock.Unlock()

	var result ModelChannelPriorityOrder
	var publishedScope map[int]int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&Channel{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		current, ids, channels, allGroups, groupOverrides, err := readModelChannelPriorityOrder(tx, modelName, group, true)
		if err != nil {
			return err
		}
		if revision == "" || revision != current.Revision {
			return ErrModelPriorityConflict
		}
		stored := allGroups
		if group != "" {
			stored = groupOverrides
		}
		changes := make([]ModelChannelPriorityChange, 0, len(stored))
		hidden := make(map[int]bool, len(channels))
		for _, channel := range channels {
			hidden[channel.Id] = channel.Hidden
		}
		for id, value := range stored {
			if !hidden[id] {
				changes = append(changes, ModelChannelPriorityChange{ID: id, Previous: int64Pointer(value)})
			}
		}
		slices.SortFunc(changes, func(left, right ModelChannelPriorityChange) int { return left.ID - right.ID })
		if err := writeModelChannelPriorityChanges(tx, modelName, group, changes); err != nil {
			return err
		}
		for _, change := range changes {
			delete(stored, change.ID)
		}
		publishedScope = stored
		// Removed persisted-only visible owners no longer belong to the next
		// canonical read. Keep the response revision identical to that read.
		channels = slices.DeleteFunc(channels, func(channel *Channel) bool {
			_, all := allGroups[channel.Id]
			_, concrete := groupOverrides[channel.Id]
			return !all && !concrete && !slices.Contains(ids, channel.Id)
		})
		result, err = buildModelChannelPriorityOrder(modelName, group, channels, allGroups, groupOverrides, changes, ids)
		return err
	})
	if err != nil {
		return ModelChannelPriorityOrder{}, err
	}
	replaceModelChannelPriorityScopeIndex(modelName, group, publishedScope)
	BumpSyncTopic(SyncTopicChannels)
	return result, nil
}

// pruneModelChannelPriorityTx deletes priority rows only through the supplied tx.
func pruneModelChannelPriorityTx(tx *gorm.DB, channelIDs []int) error {
	if len(channelIDs) == 0 {
		return nil
	}
	return tx.Where("channel_id IN ?", channelIDs).Delete(&ModelChannelPriority{}).Error
}

// publishModelChannelPriorityDeletion removes IDs from every cached scope. The
// caller holds channelPublicationLock across its commit and publication.
func publishModelChannelPriorityDeletion(channelIDs []int) {
	if len(channelIDs) == 0 {
		return
	}
	deleted := make(map[int]struct{}, len(channelIDs))
	for _, id := range channelIDs {
		deleted[id] = struct{}{}
	}
	channelSyncLock.Lock()
	for modelName, groups := range modelChannelPriorityIndex {
		for group, priorities := range groups {
			for id := range deleted {
				delete(priorities, id)
			}
			if len(priorities) == 0 {
				delete(groups, group)
			}
		}
		if len(groups) == 0 {
			delete(modelChannelPriorityIndex, modelName)
		}
	}
	BumpChannelCacheGeneration()
	channelSyncLock.Unlock()
}
