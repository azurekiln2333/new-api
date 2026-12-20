package model

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
	Tag       *string `json:"tag" gorm:"index"`
}

type AbilityWithChannel struct {
	Ability
	ChannelType int `json:"channel_type"`
}

func GetAllEnableAbilityWithChannels() ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ?", true).
		Scan(&abilities).Error
	return abilities, err
}

func GetGroupEnabledModels(group string) []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where(commonGroupCol+" = ? and enabled = ?", group, true).Distinct("model").Pluck("model", &models)
	return models
}

// IsModelConfiguredForGroups checks enabled and disabled channel abilities for
// the requested model and its routing name. A nil database reports an error so
// callers keep the no-available-channel refusal instead of claiming the model
// is unconfigured.
func IsModelConfiguredForGroups(groups []string, modelName string) (bool, error) {
	if DB == nil {
		return false, errors.New("database is not initialized")
	}
	names := []string{modelName}
	if normalized := ratio_setting.RoutingMatchModelName(modelName); normalized != "" && normalized != modelName {
		names = append(names, normalized)
	}
	var ability Ability
	result := DB.Select("channel_id").Where(map[string]any{"group": groups, "model": names}).Limit(1).Find(&ability)
	return result.RowsAffected > 0, result.Error
}

func GetEnabledModels() []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where("enabled = ?", true).Distinct("model").Pluck("model", &models)
	return models
}

func GetAllEnableAbilities() []Ability {
	var abilities []Ability
	DB.Find(&abilities, "enabled = ?", true)
	return abilities
}

func getPriority(group string, model string, retry int) (int, error) {

	var priorities []int
	err := DB.Model(&Ability{}).
		Select("DISTINCT(priority)").
		Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true).
		Order("priority DESC").              // 按优先级降序排序
		Pluck("priority", &priorities).Error // Pluck用于将查询的结果直接扫描到一个切片中

	if err != nil {
		// 处理错误
		return 0, err
	}

	if len(priorities) == 0 {
		// 如果没有查询到优先级，则返回错误
		return 0, errors.New("database consistency is broken")
	}

	// 确定要使用的优先级
	var priorityToUse int
	if retry >= len(priorities) {
		// 如果重试次数大于优先级数，则使用最小的优先级
		priorityToUse = priorities[len(priorities)-1]
	} else {
		priorityToUse = priorities[retry]
	}
	return priorityToUse, nil
}

func getChannelQuery(group string, model string, retry int) (*gorm.DB, error) {
	maxPrioritySubQuery := DB.Model(&Ability{}).Select("MAX(priority)").Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true)
	channelQuery := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = (?)", group, model, true, maxPrioritySubQuery)
	if retry != 0 {
		priority, err := getPriority(group, model, retry)
		if err != nil {
			return nil, err
		} else {
			channelQuery = DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = ?", group, model, true, priority)
		}
	}

	return channelQuery, nil
}

func GetChannel(
	group string,
	model string,
	retry int,
	filters []dto.ChannelFilter,
	policies ...ChannelSelectionPolicy,
) (*Channel, error) {
	var abilities []Ability
	err := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true).Order("priority DESC, weight DESC").Find(&abilities).Error
	if err != nil {
		return nil, err
	}
	abilities = filterAbilitiesByConstraints(abilities, model, filters)
	// Like the memory cache, retry with the routing name (for example without
	// @ modifiers) when no channel serves the exact name.
	routedModel := model
	if normalized := ratio_setting.RoutingMatchModelName(model); len(abilities) == 0 && normalized != "" && normalized != model {
		routedModel = normalized
		err = DB.Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, normalized, true).Order("priority DESC, weight DESC").Find(&abilities).Error
		if err != nil {
			return nil, err
		}
		abilities = filterAbilitiesByConstraints(abilities, model, filters)
	}
	// Resolve exact/normalized eligibility before temporary selection policy;
	// a cooldown is not permission to borrow a different model identity.
	if len(abilities) > 0 && len(policies) > 0 {
		ids := make([]int, 0, len(abilities))
		for _, ability := range abilities {
			ids = append(ids, ability.ChannelId)
		}
		var candidates []*Channel
		if err := DB.Where("id IN ?", ids).Find(&candidates).Error; err != nil {
			return nil, err
		}
		for _, policy := range policies {
			candidates = policy(candidates)
		}
		kept := make(map[int]bool, len(candidates))
		for _, candidate := range candidates {
			kept[candidate.Id] = true
		}
		abilities = slices.DeleteFunc(abilities, func(ability Ability) bool { return !kept[ability.ChannelId] })
	}
	var overrides map[int]int64
	if len(abilities) > 0 {
		var overrideErr error
		overrides, overrideErr = loadModelChannelPriorityOverrides(routedModel, group)
		if overrideErr != nil {
			common.SysLog(common.LogText("failed to load model channel priorities for routing: %s", overrideErr.Error()))
			overrides = nil
		}
		priorityOf := func(ability Ability) int64 {
			if priority, ok := overrides[ability.ChannelId]; ok {
				return priority
			}
			if ability.Priority == nil {
				return 0
			}
			return *ability.Priority
		}
		priorities := make([]int64, 0)
		seen := make(map[int64]bool)
		for _, ability := range abilities {
			priority := priorityOf(ability)
			if !seen[priority] {
				seen[priority] = true
				priorities = append(priorities, priority)
			}
		}
		sort.Slice(priorities, func(i, j int) bool { return priorities[i] > priorities[j] })
		if retry >= len(priorities) {
			retry = len(priorities) - 1
		}
		targetPriority := priorities[retry]
		abilities = lo.Filter(abilities, func(ability Ability, _ int) bool {
			return priorityOf(ability) == targetPriority
		})
	}
	channel := Channel{}
	if len(abilities) > 0 {
		// Randomly choose one
		weightSum := uint(0)
		for _, ability_ := range abilities {
			weightSum += ability_.Weight + 10
		}
		// Randomly choose one
		weight := common.GetRandomInt(int(weightSum))
		for _, ability_ := range abilities {
			weight -= int(ability_.Weight) + 10
			//log.Printf("weight: %d, ability weight: %d", weight, *ability_.Weight)
			if weight <= 0 {
				channel.Id = ability_.ChannelId
				break
			}
		}
	} else {
		return nil, nil
	}
	err = DB.First(&channel, "id = ?", channel.Id).Error
	return &channel, err
}

// filterAbilitiesByConstraints applies the same ChannelSatisfiesFilters
// predicate used by the memory-cache path. A failed channel lookup fails
// closed when a task-plugin identity is required and fails open otherwise.
func filterAbilitiesByConstraints(abilities []Ability, modelName string, filters []dto.ChannelFilter) []Ability {
	if len(abilities) == 0 {
		return nil
	}

	channelIds := make([]int, 0, len(abilities))
	seen := make(map[int]struct{}, len(abilities))
	for _, ability := range abilities {
		if _, ok := seen[ability.ChannelId]; ok {
			continue
		}
		seen[ability.ChannelId] = struct{}{}
		channelIds = append(channelIds, ability.ChannelId)
	}

	var channels []*Channel
	if err := DB.Where("id IN ?", channelIds).Find(&channels).Error; err != nil {
		if identityFilterRequiresKey(filters) {
			return nil
		}
		return abilities
	}

	channelsByID := make(map[int]*Channel, len(channels))
	for _, channel := range channels {
		channelsByID[channel.Id] = channel
	}

	filtered := make([]Ability, 0, len(abilities))
	for _, ability := range abilities {
		channel := channelsByID[ability.ChannelId]
		if ok, _ := ChannelSatisfiesFilters(channel, modelName, filters, 0); ok {
			filtered = append(filtered, ability)
		}
	}
	return filtered
}

func identityFilterRequiresKey(filters []dto.ChannelFilter) bool {
	for _, filter := range filters {
		if filter.Kind == dto.FilterTaskPluginIdentity && filter.TaskPluginKey != "" {
			return true
		}
	}
	return false
}

func (channel *Channel) AddAbilities(tx *gorm.DB) error {
	abilities := channel.channelAbilities()
	if len(abilities) == 0 {
		return nil
	}
	// choose DB or provided tx
	useDB := DB
	if tx != nil {
		useDB = tx
	}
	for _, chunk := range lo.Chunk(abilities, 50) {
		err := useDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
		if err != nil {
			return err
		}
	}
	return nil
}

// filterGroupModels narrows models to the models a group is allowed to see.
// An empty whitelist keeps every model, so channels without group scoping
// derive exactly the same model set as before.
func filterGroupModels(models []string, allowed []string) []string {
	if len(allowed) == 0 {
		return models
	}
	return lo.Filter(models, func(model string, _ int) bool {
		return slices.Contains(allowed, model)
	})
}

// channelAbilities derives the group × model pairs this channel serves through
// its public (unbound) keys. Abilities never cover keys bound to a user, because
// those serve only that user, and they honor each group's model whitelist.
func (channel *Channel) channelAbilities() []Ability {
	publicModels := channel.PublicModels()
	if len(publicModels) == 0 {
		return nil
	}
	groupModels := channel.GetOtherSettings().GroupModels
	enabled := channel.Status == common.ChannelStatusEnabled
	abilities := make([]Ability, 0, len(publicModels))
	abilitySet := make(map[string]struct{})
	for _, group := range strings.Split(channel.Group, ",") {
		for _, model := range filterGroupModels(publicModels, groupModels[group]) {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			abilities = append(abilities, Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   enabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			})
		}
	}
	return abilities
}

// PublicChannelAbilities lists the group/model pairs the channel will publish
// as abilities for its public (unbound) keys, honoring each group's model
// whitelist exactly as UpdateAbilities writes them. It is a pure read used to
// verify that a candidate configuration still offers at least one route.
func (channel *Channel) PublicChannelAbilities() []Ability {
	if channel == nil || channel.Status != common.ChannelStatusEnabled {
		return nil
	}
	return channel.channelAbilities()
}

// PublicModelServes reports whether the channel's own measured public key — the
// allocation that produced the detected model — is enabled, is permitted to
// serve modelName within its scope, has no recorded refusal for the resolved
// upstream model, and actually resolves modelName to the expected upstream
// target under the candidate configuration. A sibling public Key that publishes
// modelName to another upstream never proves the measured route exists.
func (channel *Channel) PublicModelServes(modelName, expectedUpstream string, keyEntryID int64) bool {
	if channel == nil || modelName == "" || expectedUpstream == "" || keyEntryID <= 0 || channel.Status != common.ChannelStatusEnabled {
		return false
	}
	index := slices.Index(channel.KeyEntryIDs, keyEntryID)
	if index < 0 {
		return false
	}
	if channel.ChannelInfo.IsMultiKey {
		if channel.ChannelInfo.MultiKeyUsers[index] != 0 {
			return false
		}
		if status, recorded := channel.ChannelInfo.MultiKeyStatusList[index]; recorded && status != common.ChannelStatusEnabled {
			return false
		}
	}
	upstream, ok := channel.RoutingUpstreamModelNameForKey(index, modelName)
	if !ok || upstream != expectedUpstream || !channel.KeyServesModel(index, modelName) {
		return false
	}
	return !channel.keyModelUnavailable(index, upstream)
}

func (channel *Channel) DeleteAbilities() error {
	return DB.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
}

// UpdateAbilities updates abilities of this channel.
// Make sure the channel is completed before calling this function.
func (channel *Channel) UpdateAbilities(tx *gorm.DB) error {
	isNewTx := false
	// 如果没有传入事务，创建新的事务
	if tx == nil {
		tx = DB.Begin()
		if tx.Error != nil {
			return tx.Error
		}
		isNewTx = true
		defer func() {
			if r := recover(); r != nil {
				tx.Rollback()
			}
		}()
	}

	// First delete all abilities of this channel
	err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	if err != nil {
		if isNewTx {
			tx.Rollback()
		}
		return err
	}

	// Then add new abilities
	abilities := channel.channelAbilities()
	if len(abilities) > 0 {
		for _, chunk := range lo.Chunk(abilities, 50) {
			err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
			if err != nil {
				if isNewTx {
					tx.Rollback()
				}
				return err
			}
		}
	}

	// 如果是新创建的事务，需要提交
	if isNewTx {
		return tx.Commit().Error
	}

	return nil
}

// RepairChannelMappedKeyAbilities upgrades persisted routes omitted before Key
// allowlists recognized mapped upstream names. Run after allocation migration,
// before routing starts. Only derived abilities change; configuration, allocation
// revisions and budget state remain untouched.
func RepairChannelMappedKeyAbilities(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	const batchSize = 200
	lastID := 0
	for {
		var ids []int
		if err := DB.WithContext(ctx).Model(&Channel{}).
			Where("id > ? AND model_mapping IS NOT NULL AND model_mapping <> ? AND model_mapping <> ?", lastID, "", "{}").
			Order("id").Limit(batchSize).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			err := ChannelBudgetTransaction(ctx, id, func(tx *gorm.DB) error {
				var channel Channel
				// AfterFind hydrates current authoritative allocations on this same
				// locked transaction, never from the compatibility JSON or cache.
				if err := tx.Session(&gorm.Session{Logger: logger.Discard}).First(&channel, id).Error; err != nil {
					return err
				}
				if !channel.ChannelInfo.IsMultiKey || channel.ChannelInfo.KeyEntryRevision == 0 {
					return nil
				}
				// Without mapping, the same public-scope derivation reproduces the
				// previous request-name-only behavior. Bound-only/empty scopes and
				// channels already served by an unrestricted Key are unaffected.
				requestOnly := channel
				requestOnly.ModelMapping = nil
				if slices.Equal(requestOnly.PublicModels(), channel.PublicModels()) {
					return nil
				}
				var stored []Ability
				if err := tx.Where("channel_id = ?", id).Find(&stored).Error; err != nil {
					return err
				}
				expected := channel.channelAbilities()
				byKey := make(map[[2]string]Ability, len(stored))
				for _, ability := range stored {
					byKey[[2]string{ability.Group, ability.Model}] = ability
				}
				unchanged := len(stored) == len(expected)
				for _, ability := range expected {
					if !reflect.DeepEqual(byKey[[2]string{ability.Group, ability.Model}], ability) {
						unchanged = false
						break
					}
				}
				if unchanged {
					return nil
				}
				return channel.UpdateAbilities(tx)
			})
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("repair mapped Key abilities for channel %d: %w", id, err)
			}
			lastID = id
		}
	}
}

func UpdateAbilityStatus(channelId int, status bool) error {
	return DB.Model(&Ability{}).Where("channel_id = ?", channelId).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityStatusByTag(tag string, status bool) error {
	return DB.Model(&Ability{}).Where("tag = ?", tag).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityByTag(tag string, newTag *string, priority *int64, weight *uint) error {
	ability := Ability{}
	if newTag != nil {
		ability.Tag = newTag
	}
	if priority != nil {
		ability.Priority = priority
	}
	if weight != nil {
		ability.Weight = *weight
	}
	return DB.Model(&Ability{}).Where("tag = ?", tag).Updates(ability).Error
}

var fixLock = sync.Mutex{}

func FixAbility() (int, int, error) {
	lock := fixLock.TryLock()
	if !lock {
		return 0, 0, common.NewMessage("A repair task is already running. Please try again later")
	}
	defer fixLock.Unlock()

	// truncate abilities table
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		err := DB.Exec("DELETE FROM abilities").Error
		if err != nil {
			common.SysLog(common.LogText("Delete abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	} else {
		err := DB.Exec("TRUNCATE TABLE abilities").Error
		if err != nil {
			common.SysLog(common.LogText("Truncate abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	}
	var channels []*Channel
	// Find all channels
	err := DB.Model(&Channel{}).Find(&channels).Error
	if err != nil {
		return 0, 0, err
	}
	if len(channels) == 0 {
		return 0, 0, nil
	}
	successCount := 0
	failCount := 0
	for _, chunk := range lo.Chunk(channels, 50) {
		ids := lo.Map(chunk, func(c *Channel, _ int) int { return c.Id })
		// Delete all abilities of this channel
		err = DB.Where("channel_id IN ?", ids).Delete(&Ability{}).Error
		if err != nil {
			common.SysLog(common.LogText("Delete abilities failed: %s", err.Error()))
			failCount += len(chunk)
			continue
		}
		// Then add new abilities
		for _, channel := range chunk {
			err = channel.AddAbilities(nil)
			if err != nil {
				common.SysLog(common.LogText("Add abilities for channel %d failed: %s", channel.Id, err.Error()))
				failCount++
			} else {
				successCount++
			}
		}
	}
	InitChannelCache()
	BumpSyncTopic(SyncTopicChannels)
	return successCount, failCount, nil
}
