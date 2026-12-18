package service

import (
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

func GetUserUsableGroups(userGroup string) map[string]string {
	special, _ := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.Get(userGroup)
	return ResolveUserUsableGroups(userGroup, setting.GetUserUsableGroupsCopy(), special, setting.GetGroupLevelsCopy())
}

// ResolveUserUsableGroups is shared by runtime authorization and the settings
// preview. Manual and level grants form a union, then explicit visibility rules
// apply. Hidden rules win over other grants; the user's own group stays usable.
// Optional descriptions mirror the GroupDescriptions draft (for example the
// settings preview). They relabel visible groups only and never grant access.
func ResolveUserUsableGroups(userGroup string, manual, specialSettings map[string]string, levels map[string]int, descriptions ...map[string]string) map[string]string {
	return resolveUserUsableGroups(userGroup, manual, specialSettings, levels, nil, descriptions)
}

// ResolveUserUsableGroupsWithRatio is ResolveUserUsableGroups with a GroupRatio
// draft. A nil ratioDraft keeps the saved GroupRatio, so it behaves exactly
// like ResolveUserUsableGroups.
func ResolveUserUsableGroupsWithRatio(userGroup string, manual, specialSettings map[string]string, levels map[string]int, ratioDraft map[string]float64, descriptions ...map[string]string) map[string]string {
	return resolveUserUsableGroups(userGroup, manual, specialSettings, levels, ratioDraft, descriptions)
}

// resolveUserUsableGroups is shared by runtime authorization and the settings
// preview. Manual and level grants form a union, then explicit visibility rules
// apply. Hidden rules win over other grants; the user's own group stays usable.
// Optional descriptions mirror the GroupDescriptions draft (for example the
// settings preview). They relabel visible groups only and never grant access.
// A non-nil ratioDraft replaces the saved GroupRatio for rank inheritance.
func resolveUserUsableGroups(userGroup string, manual, specialSettings map[string]string, levels map[string]int, ratioDraft map[string]float64, descriptions []map[string]string) map[string]string {
	groupsCopy := maps.Clone(manual)
	if groupsCopy == nil {
		groupsCopy = make(map[string]string)
	}
	if userGroup == "" {
		setting.ApplyGroupDescriptions(groupsCopy, descriptions...)
		applyGroupDescriptionDraft(groupsCopy, descriptions)
		return groupsCopy
	}
	if level, ranked := levels[userGroup]; ranked {
		for group, candidateLevel := range levels {
			if group == "auto" || candidateLevel > level || !groupHasRatio(group, ratioDraft) {
				continue
			}
			if _, exists := groupsCopy[group]; !exists {
				groupsCopy[group] = setting.GetUsableGroupDescription(group)
			}
		}
	}
	for specialGroup, desc := range specialSettings {
		if strings.HasPrefix(specialGroup, "-:") {
			continue
		}
		group, _ := strings.CutPrefix(specialGroup, "+:")
		groupsCopy[group] = desc
	}
	// Apply hides last so map iteration order cannot re-grant an explicit denial.
	for specialGroup := range specialSettings {
		if group, hidden := strings.CutPrefix(specialGroup, "-:"); hidden {
			delete(groupsCopy, group)
		}
	}
	// The user's assigned group remains available, including unranked groups.
	if _, ok := groupsCopy[userGroup]; !ok {
		groupsCopy[userGroup] = "User group"
	}
	setting.ApplyGroupDescriptions(groupsCopy, descriptions...)
	applyGroupDescriptionDraft(groupsCopy, descriptions)
	return groupsCopy
}

func applyGroupDescriptionDraft(groups map[string]string, descriptions []map[string]string) {
	for _, draft := range descriptions {
		for group, desc := range draft {
			if _, visible := groups[group]; visible && strings.TrimSpace(desc) != "" {
				groups[group] = desc
			}
		}
	}
}

// groupHasRatio reports whether a group is in the ratio table a preview or the
// runtime would filter by: the draft when one is supplied, else the saved one.
func groupHasRatio(group string, ratioDraft map[string]float64) bool {
	if ratioDraft != nil {
		_, ok := ratioDraft[group]
		return ok
	}
	return ratio_setting.ContainsGroupRatio(group)
}

func GroupInUserUsableGroups(userGroup, groupName string) bool {
	_, ok := GetUserUsableGroups(userGroup)[groupName]
	return ok
}

func IsUserSelectableGroup(userGroup, groupName string) bool {
	if groupName == "" || groupName == "auto" {
		return false
	}
	return GroupInUserUsableGroups(userGroup, groupName) && ratio_setting.ContainsGroupRatio(groupName)
}

// GetUserAutoGroup 根据用户分组获取自动分组设置
func GetUserAutoGroup(userGroup string) []string {
	autoGroups := make([]string, 0)
	seen := make(map[string]struct{})
	for _, group := range setting.GetAutoGroups() {
		if !IsUserSelectableGroup(userGroup, group) {
			continue
		}
		if _, ok := seen[group]; ok {
			continue
		}
		seen[group] = struct{}{}
		autoGroups = append(autoGroups, group)
	}
	return autoGroups
}

// FilterUserTokenAutoGroups applies current permissions before the current
// per-token limit. It intentionally does not fall back to the global Auto list.
func FilterUserTokenAutoGroups(userGroup string, groups []string) []string {
	maxCount := setting.GetMaxTokenAutoGroups()
	filtered := make([]string, 0, min(len(groups), maxCount))
	seen := make(map[string]struct{})
	for _, group := range groups {
		if !IsUserSelectableGroup(userGroup, group) {
			continue
		}
		if _, ok := seen[group]; ok {
			continue
		}
		seen[group] = struct{}{}
		filtered = append(filtered, group)
		if len(filtered) == maxCount {
			break
		}
	}
	return filtered
}

// GetRequestAutoGroups resolves the ordered Auto groups for the current token.
// The absence of the context value means that the token inherits the complete
// global Auto list; a present (even empty) value is an explicit token snapshot.
func GetRequestAutoGroups(c *gin.Context, userGroup string) []string {
	value, ok := common.GetContextKey(c, constant.ContextKeyTokenAutoGroups)
	if !ok {
		return GetUserAutoGroup(userGroup)
	}
	groups, ok := value.([]string)
	if !ok {
		return []string{}
	}
	return FilterUserTokenAutoGroups(userGroup, groups)
}

// GetGroupsEnabledModels 按 groups 顺序获取各分组启用的模型并去重
func GetGroupsEnabledModels(groups []string) []string {
	seen := make(map[string]struct{})
	models := make([]string, 0)
	for _, group := range groups {
		for _, modelName := range model.GetGroupEnabledModels(group) {
			if _, ok := seen[modelName]; !ok {
				seen[modelName] = struct{}{}
				models = append(models, modelName)
			}
		}
	}
	return models
}

// GetUserGroupRatio 获取用户使用某个分组的倍率
// userGroup 用户分组
// group 需要获取倍率的分组
func GetUserGroupRatio(userGroup, group string) float64 {
	ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group)
	if ok {
		return ratio
	}
	return ratio_setting.GetGroupRatio(group)
}
