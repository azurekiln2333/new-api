package controller

import (
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

// PreviewGroupVisibility uses the same resolver as token authorization. Draft
// visibility and levels are accepted only on the administrator-only route.
// An optional descriptions draft relabels visible groups without granting any.
// An optional ratio draft (group_ratio) replaces the saved GroupRatio for the
// visibility filter and rank inheritance of this preview; omitted fields keep
// the saved options, so older callers see the previous behavior. The response
// carries the visible group names and the resolver's label map.
func PreviewGroupVisibility(c *gin.Context) {
	var request struct {
		UserGroup     string                       `json:"user_group"`
		Levels        common.RawMessage            `json:"levels"`
		UsableGroups  map[string]string            `json:"usable_groups"`
		SpecialGroups map[string]map[string]string `json:"special_groups"`
		// Descriptions is the optional GroupDescriptions draft. Omitted keeps the saved option.
		Descriptions map[string]string `json:"descriptions"`
		// GroupRatio is the optional GroupRatio draft. Omitted keeps the saved option.
		GroupRatio *common.RawMessage `json:"group_ratio"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.UserGroup == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	levels, err := setting.ParseGroupLevels(string(request.Levels))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var ratioDraft map[string]float64
	if request.GroupRatio != nil && len(*request.GroupRatio) > 0 && string(*request.GroupRatio) != "null" {
		if err := common.Unmarshal(*request.GroupRatio, &ratioDraft); err != nil || ratioDraft == nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	groups := service.ResolveUserUsableGroupsWithRatio(request.UserGroup, request.UsableGroups, request.SpecialGroups[request.UserGroup], levels, ratioDraft, request.Descriptions)
	descriptions := make(map[string]string, len(groups))
	for group, desc := range groups {
		descriptions[group] = desc
	}
	visible := make([]string, 0, len(groups))
	for group := range groups {
		// The authorized auto pseudo group is kept regardless of the ratio
		// table; every other group needs a row in the table the preview uses.
		if group == "auto" || groupHasPreviewRatio(group, ratioDraft) {
			visible = append(visible, group)
		}
	}
	slices.Sort(visible)
	common.ApiSuccess(c, gin.H{"groups": visible, "descriptions": descriptions})
}

func groupHasPreviewRatio(group string, ratioDraft map[string]float64) bool {
	if ratioDraft != nil {
		_, ok := ratioDraft[group]
		return ok
	}
	return ratio_setting.ContainsGroupRatio(group)
}

func GetGroups(c *gin.Context) {
	groupNames := make([]string, 0)
	for groupName := range ratio_setting.GetGroupRatioCopy() {
		groupNames = append(groupNames, groupName)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    groupNames,
	})
}

func GetUserGroups(c *gin.Context) {
	usableGroups := make(map[string]map[string]any)
	userGroup := ""
	// /api/user/groups is public: anonymous callers have no user to look up.
	if userId := c.GetInt("id"); userId > 0 {
		userGroup, _ = model.GetUserGroup(userId, false)
	}
	userUsableGroups := service.GetUserUsableGroups(userGroup)
	for groupName, _ := range ratio_setting.GetGroupRatioCopy() {
		// UserUsableGroups contains the groups that the user can use
		if desc, ok := userUsableGroups[groupName]; ok {
			usableGroups[groupName] = map[string]any{
				"ratio": service.GetUserGroupRatio(userGroup, groupName),
				"desc":  desc,
			}
		}
	}
	if _, ok := userUsableGroups["auto"]; ok {
		usableGroups["auto"] = map[string]any{
			"ratio": "auto",
			"desc":  setting.GetUsableGroupDescription("auto"),
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    usableGroups,
	})
}
