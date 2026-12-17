package setting

import (
	"maps"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

// The default descriptions are English source keys that the web console
// translates; descriptions an administrator saves are shown as written.
var userUsableGroups = map[string]string{
	"default": "Default group",
	"vip":     "VIP group",
}

// Descriptions share the lock with the legacy labels, but never grant access.
var groupDescriptions = map[string]string{}
var userUsableGroupsMutex sync.RWMutex

func GetUserUsableGroupsCopy() map[string]string {
	userUsableGroupsMutex.RLock()
	defer userUsableGroupsMutex.RUnlock()

	copyUserUsableGroups := make(map[string]string)
	maps.Copy(copyUserUsableGroups, userUsableGroups)
	return copyUserUsableGroups
}

func UserUsableGroups2JSONString() string {
	userUsableGroupsMutex.RLock()
	defer userUsableGroupsMutex.RUnlock()

	jsonBytes, err := common.Marshal(userUsableGroups)
	if err != nil {
		common.SysLog(common.LogText("error marshalling user groups: %s", err.Error()))
	}
	return string(jsonBytes)
}

func UpdateUserUsableGroupsByJSONString(jsonStr string) error {
	userUsableGroupsMutex.Lock()
	defer userUsableGroupsMutex.Unlock()

	userUsableGroups = make(map[string]string)
	return common.UnmarshalJsonStr(jsonStr, &userUsableGroups)
}

var groupLevels = map[string]int{}
var groupLevelsMutex sync.RWMutex

func GetGroupLevelsCopy() map[string]int {
	groupLevelsMutex.RLock()
	defer groupLevelsMutex.RUnlock()
	return maps.Clone(groupLevels)
}

func GroupLevels2JSONString() string {
	encoded, _ := common.Marshal(GetGroupLevelsCopy())
	return string(encoded)
}

func ParseGroupLevels(value string) (map[string]int, error) {
	var parsed map[string]*int
	if err := common.UnmarshalJsonStr(value, &parsed); err != nil || parsed == nil {
		return nil, common.NewMessage("Group levels must map group names to integers")
	}
	levels := make(map[string]int, len(parsed))
	for group, level := range parsed {
		if strings.TrimSpace(group) == "" || strings.TrimSpace(group) != group || group == "auto" || level == nil || *level < -2147483648 || *level > 2147483647 {
			return nil, common.NewMessage("Group levels must map group names to integers")
		}
		levels[group] = *level
	}
	return levels, nil
}

func UpdateGroupLevelsByJSONString(value string) error {
	levels, err := ParseGroupLevels(value)
	if err != nil {
		return err
	}
	groupLevelsMutex.Lock()
	defer groupLevelsMutex.Unlock()
	groupLevels = levels
	return nil
}

func GetGroupDescriptionsCopy() map[string]string {
	userUsableGroupsMutex.RLock()
	defer userUsableGroupsMutex.RUnlock()
	return maps.Clone(groupDescriptions)
}

func GroupDescriptions2JSONString() string {
	encoded, _ := common.Marshal(GetGroupDescriptionsCopy())
	return string(encoded)
}

func ParseGroupDescriptions(value string) (map[string]string, error) {
	if !utf8.ValidString(value) {
		return nil, common.NewMessage("Invalid parameters")
	}
	var parsed map[string]*string
	if err := common.UnmarshalJsonStr(value, &parsed); err != nil || parsed == nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	descriptions := make(map[string]string, len(parsed))
	for group, desc := range parsed {
		if group == "" || strings.TrimSpace(group) != group || desc == nil {
			return nil, common.NewMessage("Invalid parameters")
		}
		// A cleared description restores the label supplied by the grant.
		if strings.TrimSpace(*desc) != "" {
			descriptions[group] = *desc
		}
	}
	return descriptions, nil
}

func UpdateGroupDescriptionsByJSONString(value string) error {
	descriptions, err := ParseGroupDescriptions(value)
	if err != nil {
		return err
	}
	userUsableGroupsMutex.Lock()
	defer userUsableGroupsMutex.Unlock()
	groupDescriptions = descriptions
	return nil
}

// ApplyGroupDescriptions relabels only the caller's already visible groups.
// Groups present in exclude are left to the caller's own draft value.
func ApplyGroupDescriptions(groups map[string]string, exclude ...map[string]string) {
	userUsableGroupsMutex.RLock()
	defer userUsableGroupsMutex.RUnlock()
	if len(groupDescriptions) == 0 {
		return
	}
	for group := range groups {
		excluded := false
		for _, draft := range exclude {
			if _, ok := draft[group]; ok {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}
		if desc, ok := groupDescriptions[group]; ok {
			groups[group] = desc
		}
	}
}

func GetUsableGroupDescription(groupName string) string {
	userUsableGroupsMutex.RLock()
	defer userUsableGroupsMutex.RUnlock()

	if desc, ok := groupDescriptions[groupName]; ok {
		return desc
	}
	if desc, ok := userUsableGroups[groupName]; ok {
		return desc
	}
	return groupName
}
