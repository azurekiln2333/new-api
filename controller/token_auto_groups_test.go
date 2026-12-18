package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func configureTokenAutoGroupsTest(t *testing.T, maxCount string, autoGroups string) {
	t.Helper()
	originalMax := setting.GetMaxTokenAutoGroups()
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups(maxCount))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(autoGroups))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(stringInt(originalMax)))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
}

func stringInt(value int) string {
	return fmt.Sprintf("%d", value)
}

func setupTokenAutoGroupsControllerTest(t *testing.T) *model.User {
	t.Helper()
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	user := &model.User{
		Id:       101,
		Username: "token-auto-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	return user
}

func baseAutoTokenRequest(name string) map[string]any {
	return map[string]any{
		"name":              name,
		"expired_time":      -1,
		"remain_quota":      0,
		"unlimited_quota":   true,
		"group":             "auto",
		"cross_group_retry": true,
	}
}

func newTokenAutoGroupsAuthenticatedContext(t *testing.T, method string, target string, body any, userID int) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, method, target, body, userID)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	return ctx, recorder
}

func TestAddTokenEmptyAutoGroupsInheritGlobalAuto(t *testing.T) {
	tests := []struct {
		name         string
		includeField bool
		value        any
	}{
		{name: "omitted"},
		{name: "null", includeField: true, value: nil},
		{name: "empty array", includeField: true, value: []string{}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("create-" + test.name)
			if test.includeField {
				request["auto_groups"] = test.value
			}

			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)

			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)
			var token model.Token
			require.NoError(t, model.DB.Where("name = ?", request["name"]).First(&token).Error)
			assert.Empty(t, token.AutoGroups)
			assert.True(t, token.CrossGroupRetry)
			payload, err := common.Marshal(buildMaskedTokenResponse(&token))
			require.NoError(t, err)
			var responseData map[string]any
			require.NoError(t, common.Unmarshal(payload, &responseData))
			assert.Nil(t, responseData["auto_groups"])
		})
	}
}

func TestAddTokenPersistsOrderedAutoGroupsSnapshot(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	request := baseAutoTokenRequest("ordered-snapshot")
	request["auto_groups"] = []string{"vip", "default"}

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	var token model.Token
	require.NoError(t, model.DB.Where("name = ?", "ordered-snapshot").First(&token).Error)
	assert.JSONEq(t, `["vip","default"]`, token.AutoGroups)

	getCtx, getRecorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/"+stringInt(token.Id), nil, user.Id)
	getCtx.Params = append(getCtx.Params, gin.Param{Key: "id", Value: stringInt(token.Id)})
	GetToken(getCtx)
	getResponse := decodeAPIResponse(t, getRecorder)
	require.True(t, getResponse.Success)
	var data struct {
		AutoGroups []string `json:"auto_groups"`
	}
	require.NoError(t, common.Unmarshal(getResponse.Data, &data))
	assert.Equal(t, []string{"vip", "default"}, data.AutoGroups)
}

func TestUpdateTokenAutoGroupsTriStateAndNonAutoCleanup(t *testing.T) {
	tests := []struct {
		name               string
		includeField       bool
		value              any
		group              string
		expectedAutoGroups string
		expectedRetry      bool
	}{
		{name: "omitted preserves", group: "auto", expectedAutoGroups: `["vip","default"]`, expectedRetry: true},
		{name: "null inherits", includeField: true, value: nil, group: "auto", expectedRetry: true},
		{name: "empty inherits", includeField: true, value: []string{}, group: "auto", expectedRetry: true},
		{name: "non auto clears and disables retry", includeField: true, value: []string{"vip"}, group: "default"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			token := seedToken(t, model.DB, user.Id, "update-auto", "update-auto-key")
			token.Group = "auto"
			token.CrossGroupRetry = true
			require.NoError(t, token.SetAutoGroups([]string{"vip", "default"}))
			require.NoError(t, model.DB.Save(token).Error)

			request := baseAutoTokenRequest("updated-auto")
			request["id"] = token.Id
			request["status"] = common.TokenStatusEnabled
			request["group"] = test.group
			if test.includeField {
				request["auto_groups"] = test.value
			}
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", request, user.Id)
			UpdateToken(ctx)
			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)

			var updated model.Token
			require.NoError(t, model.DB.First(&updated, token.Id).Error)
			if test.expectedAutoGroups == "" {
				assert.Empty(t, updated.AutoGroups)
			} else {
				assert.JSONEq(t, test.expectedAutoGroups, updated.AutoGroups)
			}
			assert.Equal(t, test.expectedRetry, updated.CrossGroupRetry)
		})
	}
}

func TestAddTokenRejectsInvalidAutoGroups(t *testing.T) {
	tests := []struct {
		name     string
		maxCount string
		groups   []string
	}{
		{name: "over limit", maxCount: "1", groups: []string{"default", "vip"}},
		{name: "duplicate", maxCount: "5", groups: []string{"default", "default"}},
		{name: "auto pseudo group", maxCount: "5", groups: []string{"auto"}},
		{name: "unavailable", maxCount: "5", groups: []string{"missing"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, test.maxCount, `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("invalid-" + test.name)
			request["auto_groups"] = test.groups

			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)

			response := decodeAPIResponse(t, recorder)
			assert.False(t, response.Success)
			var count int64
			require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestGetTokenAutoGroupsReturnsFullFilteredGlobalOrderAndLimit(t *testing.T) {
	configureTokenAutoGroupsTest(t, "1", `["vip","missing","default"]`)
	user := setupTokenAutoGroupsControllerTest(t)

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/auto-groups", nil, user.Id)
	GetTokenAutoGroups(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var data struct {
		Groups   []string `json:"groups"`
		MaxCount int      `json:"max_count"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.Equal(t, []string{"vip", "default"}, data.Groups)
	assert.Equal(t, 1, data.MaxCount)
}

func TestPreviewGroupVisibilityAcceptsDescriptionsDraft(t *testing.T) {
	originalRatios := ratio_setting.GroupRatio2JSONString()
	// Every group the ranked fixture grants has a ratio, and hidden stays in
	// the table so its denial is proven by the resolver rather than the filter.
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"manual":1,"extra":1,"own":1,"hidden":1}`))
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
	preview := func(body map[string]any) []string {
		ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/group/preview", body, 1)
		PreviewGroupVisibility(ctx)
		response := decodeAPIResponse(t, recorder)
		require.True(t, response.Success, response.Message)
		var data struct {
			Groups []string `json:"groups"`
		}
		require.NoError(t, common.Unmarshal(response.Data, &data))
		return data.Groups
	}
	// The preview keeps the saved ratio filter: hidden is in the ratio table but never granted,
	// while a rank that does not include own cannot inherit the ranked groups.
	base := map[string]any{
		"user_group":     "own",
		"levels":         map[string]int{"default": 1, "vip": 2},
		"usable_groups":  map[string]string{"manual": "Manual"},
		"special_groups": map[string]map[string]string{"own": {"+:extra": "Extra"}},
	}
	assert.Equal(t, []string{"extra", "manual", "own"}, preview(base))
	for _, draft := range []map[string]string{
		{"default": "Standard", "vip": " ", "extra": "Special"},
		{"hidden": "Hidden"},
	} {
		base["descriptions"] = draft
		// Descriptions relabel visible groups only; blank drafts fall back and hidden groups stay hidden.
		assert.Equal(t, []string{"extra", "manual", "own"}, preview(base))
	}

	// Ranked inheritance needs the ratio table and the level map to agree.
	owned := map[string]any{
		"user_group":     "own",
		"levels":         map[string]int{"own": 3, "default": 1, "vip": 2, "manual": 1, "extra": 2, "hidden": 4},
		"usable_groups":  map[string]string{"manual": "Manual"},
		"special_groups": map[string]map[string]string{"own": {"+:extra": "Extra", "-:hidden": "remove"}},
	}
	assert.Equal(t, []string{"default", "extra", "manual", "own", "vip"}, preview(owned))
	owned["descriptions"] = map[string]string{"default": "Standard", "vip": " ", "extra": "Special", "hidden": "Hidden"}
	assert.Equal(t, []string{"default", "extra", "manual", "own", "vip"}, preview(owned))
	owned["descriptions"] = map[string]string{"hidden": "Hidden"}
	assert.Equal(t, []string{"default", "extra", "manual", "own", "vip"}, preview(owned))
}

// A ratio draft changes the preview filter and rank inheritance in the same
// request; omitting it keeps the saved-ratio behavior. The response carries the
// filtered group names and the resolver's label map for the same draft.
func TestPreviewGroupVisibilityAcceptsRatioDraft(t *testing.T) {
	originalRatios := ratio_setting.GroupRatio2JSONString()
	originalDescriptions := setting.GroupDescriptions2JSONString()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"staff":2,"vip":1,"hidden":1}`))
	require.NoError(t, setting.UpdateGroupDescriptionsByJSONString(`{}`))
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
		require.NoError(t, setting.UpdateGroupDescriptionsByJSONString(originalDescriptions))
	})
	preview := func(body map[string]any) ([]string, map[string]string) {
		ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/group/preview", body, 1)
		PreviewGroupVisibility(ctx)
		response := decodeAPIResponse(t, recorder)
		require.True(t, response.Success, response.Message)
		var data struct {
			Groups       []string          `json:"groups"`
			Descriptions map[string]string `json:"descriptions"`
		}
		require.NoError(t, common.Unmarshal(response.Data, &data))
		return data.Groups, data.Descriptions
	}
	expectGroups := func(body map[string]any, want ...string) map[string]string {
		groups, descriptions := preview(body)
		assert.Equal(t, want, groups)
		return descriptions
	}

	// Saved groups only: every ranked group below vip is inherited, and vip is
	// the user's own group. hidden ranks above vip and is not granted.
	saved := map[string]any{
		"user_group":     "vip",
		"levels":         map[string]int{"default": 1, "staff": 2, "vip": 3, "hidden": 4},
		"usable_groups":  map[string]string{},
		"special_groups": map[string]map[string]string{},
		"descriptions":   map[string]string{},
	}
	expectGroups(saved, "default", "staff", "vip")

	// An explicit hide wins over the saved table and the draft alike: hidden
	// ranks below vip and has a ratio in both tables, yet is not visible.
	saved["special_groups"] = map[string]map[string]string{"vip": {"-:hidden": "remove"}}
	saved["group_ratio"] = map[string]float64{"default": 1, "staff": 1, "vip": 1, "hidden": 1}
	expectGroups(saved, "default", "staff", "vip")

	// A draft that drops staff from the ratio table: hidden, ranked below vip
	// and in the draft, would be granted, but the explicit hide removes it.
	draft := map[string]any{
		"user_group":     "vip",
		"levels":         map[string]int{"default": 1, "staff": 2, "vip": 3, "hidden": 1},
		"usable_groups":  map[string]string{},
		"special_groups": map[string]map[string]string{"vip": {"-:hidden": "remove"}},
		"descriptions":   map[string]string{},
		"group_ratio":    map[string]float64{"default": 1, "vip": 1, "hidden": 1},
	}
	expectGroups(draft, "default", "vip")
	draft["group_ratio"] = map[string]float64{"default": 1, "staff": 1, "vip": 1, "hidden": 1}
	expectGroups(draft, "default", "staff", "vip")

	// A draft can add a ranked group the saved table lacks.
	draft["levels"] = map[string]int{"default": 1, "staff": 2, "extra": 1, "vip": 3}
	draft["group_ratio"] = map[string]float64{"default": 1, "staff": 1, "vip": 1, "extra": 1}
	expectGroups(draft, "default", "extra", "staff", "vip")
	draft["levels"] = map[string]int{"default": 1, "extra": 2, "vip": 3}
	draft["special_groups"] = map[string]map[string]string{}
	expectGroups(draft, "default", "extra", "vip")

	// Omitting group_ratio keeps the saved filter: extra is not in the saved
	// table, so it is dropped; staff returns once the levels rank it again.
	delete(draft, "group_ratio")
	draft["levels"] = map[string]int{"default": 1, "staff": 2, "vip": 3}
	expectGroups(draft, "default", "staff", "vip")
	draft["levels"] = map[string]int{"default": 1, "extra": 2, "vip": 3}

	// An explicitly hidden group stays hidden even when the draft table and the
	// levels would grant it: hidden ranks below vip and has a draft ratio.
	draft["group_ratio"] = map[string]float64{"default": 1, "vip": 1, "extra": 1, "hidden": 1}
	draft["levels"] = map[string]int{"default": 1, "hidden": 1, "extra": 2, "vip": 3}
	draft["usable_groups"] = map[string]string{"hidden": "Hidden"}
	draft["special_groups"] = map[string]map[string]string{"vip": {"-:hidden": "remove"}}
	expectGroups(draft, "default", "extra", "vip")

	// The authorized auto pseudo group survives a ratio draft without its own
	// ratio entry. Unauthorized auto is not added; an explicit hide removes it.
	auto := map[string]any{
		"user_group":     "default",
		"levels":         map[string]int{"default": 1},
		"usable_groups":  map[string]string{"auto": "Auto"},
		"special_groups": map[string]map[string]string{},
		"descriptions":   map[string]string{},
		"group_ratio":    map[string]float64{"default": 1},
	}
	descriptions := expectGroups(auto, "auto", "default")
	assert.Contains(t, descriptions, "auto")
	auto["special_groups"] = map[string]map[string]string{"default": {"-:auto": "remove"}}
	expectGroups(auto, "default")
	auto["usable_groups"] = map[string]string{}
	auto["special_groups"] = map[string]map[string]string{}
	expectGroups(auto, "default")

	// The preview labels follow the same draft the save would write: a cleared
	// draft description does not fall back to the saved description but to the
	// grant label, a rule label applies when no description is set, and a draft
	// description overrides both.
	require.NoError(t, setting.UpdateGroupDescriptionsByJSONString(`{"vip":"Independent","extra":"Saved extra"}`))
	labeled := map[string]any{
		"user_group":     "default",
		"levels":         map[string]int{"default": 1, "extra": 1, "vip": 1},
		"usable_groups":  map[string]string{"default": "Standard access", "vip": "Legacy"},
		"special_groups": map[string]map[string]string{"default": {"+:extra": "Extra rule"}},
		"descriptions":   map[string]string{"vip": "", "extra": ""},
		"group_ratio":    map[string]float64{"default": 1, "extra": 1, "vip": 1},
	}
	descriptions = expectGroups(labeled, "default", "extra", "vip")
	assert.Equal(t, "Standard access", descriptions["default"])
	assert.Equal(t, "Extra rule", descriptions["extra"], "a cleared draft description falls back to the rule label")
	assert.Equal(t, "Legacy", descriptions["vip"], "a cleared draft description falls back to the manual label")
	labeled["descriptions"] = map[string]string{"vip": "Draft"}
	descriptions = expectGroups(labeled, "default", "extra", "vip")
	assert.Equal(t, "Draft", descriptions["vip"])

	// A malformed draft is rejected rather than silently ignored.
	labeled["group_ratio"] = "not-a-map"
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/group/preview", labeled, 1)
	PreviewGroupVisibility(ctx)
	assert.False(t, decodeAPIResponse(t, recorder).Success)
}
