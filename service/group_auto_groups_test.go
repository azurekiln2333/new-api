package service

import (
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func configureRequestAutoGroupsTest(t *testing.T) {
	t.Helper()
	originalMax := setting.GetMaxTokenAutoGroups()
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["vip","default","svip"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP","svip":"SVIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"svip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMax)))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
}

func newRequestAutoGroupsContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	return ctx
}

func TestGetRequestAutoGroupsInheritedListIsNotLimited(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	ctx := newRequestAutoGroupsContext()

	groups := GetRequestAutoGroups(ctx, "default")

	assert.Equal(t, []string{"vip", "default", "svip"}, groups)
}

func TestGetRequestAutoGroupsFiltersBeforeApplyingCurrentLimit(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"revoked", "vip", "default", "svip"})
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))

	groups := GetRequestAutoGroups(ctx, "default")

	assert.Equal(t, []string{"vip", "default"}, groups)
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("1"))
	assert.Equal(t, []string{"vip"}, GetRequestAutoGroups(ctx, "default"))
}

func TestGetRequestAutoGroupsDoesNotFallBackAfterPermissionChange(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))

	groups := GetRequestAutoGroups(ctx, "default")

	assert.Empty(t, groups)
}

func TestGroupLevelsUnionAndAuthorization(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	levels := setting.GroupLevels2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateGroupLevelsByJSONString(levels)) })
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"svip":1,"ultra":1,"ultramax":1,"unranked":1}`))
	require.NoError(t, setting.UpdateGroupLevelsByJSONString(`{"default":0,"vip":1,"svip":2,"ultra":3,"ultramax":4}`))
	ordered := []string{"default", "vip", "svip", "ultra", "ultramax"}
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["default","vip","svip","ultra","ultramax"]`))
	for i, group := range ordered {
		visible := GetUserUsableGroups(group)
		assert.Len(t, visible, i+1)
		for j, candidate := range ordered {
			assert.Equal(t, j <= i, IsUserSelectableGroup(group, candidate), "%s -> %s", group, candidate)
		}
		assert.Equal(t, ordered[:i+1], GetUserAutoGroup(group))
	}
	assert.Equal(t, map[string]string{"unranked": "User group"}, GetUserUsableGroups("unranked"))
	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"ultramax", "vip", "default"})
	assert.Equal(t, []string{"default"}, GetRequestAutoGroups(ctx, "default"), "forged or stale token groups cannot grant higher-level access")
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"ultramax":"Manual grant"}`))
	assert.True(t, IsUserSelectableGroup("default", "ultramax"), "explicit grants remain a union")
	for _, invalid := range []string{`null`, `{"vip":null}`, `{"vip":1.5}`, `{"auto":1}`, `{"vip":2147483648}`} {
		assert.Error(t, setting.UpdateGroupLevelsByJSONString(invalid))
	}
	assert.Equal(t, 1, setting.GetGroupLevelsCopy()["vip"], "invalid settings leave permissions intact")
}

func TestGroupDescriptionsOnlyRelabelUsableGroups(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	previousDescriptions := setting.GroupDescriptions2JSONString()
	previousLevels := setting.GroupLevels2JSONString()
	t.Cleanup(func() {
		assert.NoError(t, setting.UpdateGroupDescriptionsByJSONString(previousDescriptions))
		assert.NoError(t, setting.UpdateGroupLevelsByJSONString(previousLevels))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"manual":"Old label","legacy":"Legacy","auto":"Old auto"}`))
	require.NoError(t, setting.UpdateGroupLevelsByJSONString(`{"default":1,"vip":2,"svip":3}`))
	require.NoError(t, setting.UpdateGroupDescriptionsByJSONString(`{
		"manual":"Public", "legacy":"", "auto":"Automatic", "default":"Standard", "vip":"Premium",
		"extra":"Special", "own":"My group", "svip":"Higher tier", "unknown":"Not a grant"
	}`))

	assert.Equal(t, "Automatic", setting.GetUsableGroupDescription("auto"))
	assert.Equal(t, "Legacy", setting.GetUsableGroupDescription("legacy"))
	assert.Equal(t, map[string]string{"manual": "Public", "legacy": "Legacy", "auto": "Automatic"}, GetUserUsableGroups(""))
	assert.Equal(t, map[string]string{
		"manual": "Public", "legacy": "Legacy", "auto": "Automatic", "default": "Standard", "vip": "Premium",
	}, GetUserUsableGroups("vip"))
	assert.False(t, IsUserSelectableGroup("vip", "svip"))
	assert.Equal(t, []string{"vip", "default"}, GetUserAutoGroup("vip"))

	manual := map[string]string{"manual": "Preview label", "default": "Hidden"}
	rules := map[string]string{"+:extra": "Rule label", "legacy-rule": "Legacy rule", "-:default": "remove", "-:own": "remove"}
	assert.Equal(t, map[string]string{
		"manual": "Public", "extra": "Special", "legacy-rule": "Legacy rule", "own": "My group",
	}, ResolveUserUsableGroups("own", manual, rules, nil))
	// A draft relabels visible groups only; blank or unseen entries grant nothing.
	assert.Equal(t, map[string]string{
		"manual": "Draft manual", "extra": "Draft extra", "legacy-rule": "Legacy rule", "own": "My group",
	}, ResolveUserUsableGroups("own", manual, rules, nil, map[string]string{
		"manual": "Draft manual", "extra": "Draft extra", "default": "Hidden draft", "svip": " ", "ghost": "Ghost",
	}))
	// The global manual grants are passed explicitly so the anonymous branch can be checked apart from setting defaults.
	global := map[string]string{"manual": "Old label", "legacy": "Legacy", "auto": "Old auto"}
	assert.Equal(t, map[string]string{"manual": "Draft", "legacy": "Legacy", "auto": "Automatic"},
		ResolveUserUsableGroups("", global, nil, nil, map[string]string{"manual": "Draft", "ghost": "Ghost"}))
	assert.Equal(t, map[string]string{"manual": "Public", "legacy": "Legacy", "auto": "Automatic"},
		ResolveUserUsableGroups("", global, nil, nil))
	assert.Equal(t, map[string]string{"manual": "Draft"},
		ResolveUserUsableGroups("", map[string]string{"manual": "Old"}, nil, nil, map[string]string{"manual": "Draft"}))

	require.NoError(t, setting.UpdateGroupDescriptionsByJSONString(`{}`))
	assert.Equal(t, "Old label", setting.GetUsableGroupDescription("manual"))
	assert.Equal(t, "default", setting.GetUsableGroupDescription("default"))
	assert.Equal(t, "default", GetUserUsableGroups("vip")["default"])
	assert.Equal(t, map[string]string{
		"manual": "Preview label", "extra": "Rule label", "legacy-rule": "Legacy rule", "own": "User group",
	}, ResolveUserUsableGroups("own", manual, rules, nil))
}

func TestGroupLevelsRespectExplicitVisibility(t *testing.T) {
	configureRequestAutoGroupsTest(t)
	previousLevels := setting.GroupLevels2JSONString()
	special := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	previousSpecial := special.ReadAll()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateGroupLevelsByJSONString(previousLevels))
		special.Clear()
		special.AddAll(previousSpecial)
	})
	require.NoError(t, setting.UpdateGroupLevelsByJSONString(`{"default":0,"vip":1,"svip":2}`))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["default","vip","svip"]`))

	for _, test := range []struct {
		name       string
		userGroup  string
		manual     string
		rules      map[string]string
		wantGroups []string
	}{
		{
			name:       "global manual grants remain independent of levels",
			userGroup:  "default",
			manual:     `{"default":"Default","vip":"VIP","svip":"SVIP"}`,
			wantGroups: []string{"default", "vip", "svip"},
		},
		{
			name:       "hidden inherited group is not restored by levels",
			userGroup:  "svip",
			manual:     `{}`,
			rules:      map[string]string{"-:vip": "remove"},
			wantGroups: []string{"default", "svip"},
		},
		{
			name:       "hide wins over global and conflicting explicit grants",
			userGroup:  "default",
			manual:     `{"vip":"Global grant"}`,
			rules:      map[string]string{"vip": "Legacy grant", "+:vip": "Extra grant", "-:vip": "remove"},
			wantGroups: []string{"default"},
		},
		{
			name:       "explicit grant can add a higher level",
			userGroup:  "default",
			manual:     `{}`,
			rules:      map[string]string{"+:svip": "Extra grant"},
			wantGroups: []string{"default", "svip"},
		},
		{
			name:       "the user own group remains available",
			userGroup:  "vip",
			manual:     `{}`,
			rules:      map[string]string{"-:vip": "remove"},
			wantGroups: []string{"default", "vip"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(test.manual))
			special.Clear()
			special.Set(test.userGroup, test.rules)
			visible := GetUserUsableGroups(test.userGroup)
			assert.Len(t, visible, len(test.wantGroups))
			for _, group := range test.wantGroups {
				assert.Contains(t, visible, group)
			}
			assert.Equal(t, test.wantGroups, GetUserAutoGroup(test.userGroup))
		})
	}
}

func TestResolveUserUsableGroupsWithRatioDraft(t *testing.T) {
	previousRatios := ratio_setting.GroupRatio2JSONString()
	previousDescriptions := setting.GroupDescriptions2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousRatios))
		require.NoError(t, setting.UpdateGroupDescriptionsByJSONString(previousDescriptions))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	require.NoError(t, setting.UpdateGroupDescriptionsByJSONString(`{}`))

	// Saved ratios: vip inherits by rank. The draft replaces the ratio table for
	// rank inheritance; a ranked key whose ratio the draft removes is not
	// inherited, and an unranked group never inherits regardless of the table.

	levels := map[string]int{"default": 1, "vip": 2, "extra": 1}
	saved := ResolveUserUsableGroups("vip", nil, nil, levels)
	assert.Contains(t, saved, "default")
	assert.NotContains(t, saved, "extra")
	draft := ResolveUserUsableGroupsWithRatio("vip", nil, nil, levels, map[string]float64{"vip": 1, "extra": 1})
	assert.NotContains(t, draft, "default", "the draft dropped default from the ratio table")
	assert.Contains(t, draft, "extra", "the draft added extra to the ratio table")
	assert.Contains(t, draft, "vip")
	assert.Equal(t, "VIP group", draft["vip"], "the user's own group is usable; the saved description comes from settings")
	assert.NotContains(t,
		ResolveUserUsableGroupsWithRatio("unranked", nil, nil, levels, map[string]float64{"default": 1, "vip": 1}),
		"default")
	// A nil draft behaves exactly like the saved-ratio resolver.
	assert.Equal(t, saved, ResolveUserUsableGroupsWithRatio("vip", nil, nil, levels, nil))

	// An explicitly hidden group (ranked below vip and in the draft) stays
	// denied; a declared description labels only the groups the resolver merged.
	manual := map[string]string{"hidden": "Hidden"}
	rules := map[string]string{"-:hidden": "remove"}
	hiddenLevels := map[string]int{"default": 1, "hidden": 1, "vip": 3}
	withDraft := ResolveUserUsableGroupsWithRatio("vip", manual, rules, hiddenLevels, map[string]float64{"default": 1, "vip": 1, "hidden": 1})
	assert.NotContains(t, withDraft, "hidden")
	assert.Contains(t, withDraft, "default")
	assert.Equal(t, map[string]string{"default": "Standard", "vip": "Standard"},
		ResolveUserUsableGroupsWithRatio("vip", nil, nil, levels, nil, map[string]string{
			"default": "Standard", "extra": "Extra", "vip": "Standard", "hidden": "Hidden",
		}))
}
