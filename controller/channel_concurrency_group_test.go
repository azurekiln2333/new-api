package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// postConcurrencyGroupAction posts one group action with a fresh gin context,
// mirroring postMultiKeyManage but without the multi-key payload helpers.
func postConcurrencyGroupAction(t *testing.T, request MultiKeyManageRequest) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	payload, err := common.Marshal(request)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	ManageMultiKeys(c)
	return recorder
}

func decodeResponseData(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var result map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	require.Equal(t, true, result["success"], recorder.Body.String())
	data, _ := result["data"].(map[string]any)
	return data
}

func TestChannelConcurrencyGroupManagement(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "group-a\ngroup-b\ngroup-c", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	require.True(t, multiKeyActionRequiresSensitiveWrite("create_concurrency_group"))
	require.True(t, multiKeyActionRequiresSensitiveWrite("set_key_concurrency_group"))
	require.False(t, multiKeyActionRequiresSensitiveWrite("get_concurrency_groups"))

	name := "Shared pool"
	limit := []byte("20")
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	revision := loaded.ChannelInfo.KeyEntryRevision
	create := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "create_concurrency_group",
		ExpectedRevision: &revision, Name: &name, MaxConcurrentRequests: limit,
	})
	data := decodeResponseData(t, create)
	assert.Equal(t, "1", data["group_id"])
	assert.Equal(t, float64(revision+1), data["revision"])

	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.ChannelInfo.ConcurrencyGroups, 1)
	assert.Equal(t, "Shared pool", loaded.ChannelInfo.ConcurrencyGroups[0].Name)
	assert.Equal(t, 20, loaded.ChannelInfo.ConcurrencyGroups[0].MaxConcurrentRequests)
	assert.Equal(t, int64(1), loaded.ChannelInfo.ConcurrencyGroupSequence)

	// A stale expected revision from the previous write is rejected.
	staleName := "Stale"
	stale := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "create_concurrency_group",
		ExpectedRevision: &revision, Name: &staleName, MaxConcurrentRequests: limit,
	})
	assert.Equal(t, http.StatusConflict, stale.Code)

	// Assign the second Key to the group by entry ID and Key revision. The
	// Key's own independent limit is cleared: one pool identity at a time.
	position := 1
	entryID := loaded.KeyEntryIDStrings[position]
	groupID := "1"
	revision = loaded.ChannelInfo.KeyEntryRevision
	entryRev := loaded.KeyEntryRevisions[position]
	setGroup := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "set_key_concurrency_group",
		ExpectedRevision: &revision, KeyEntryID: entryID, KeyIndex: &position,
		ExpectedRev: &entryRev, ConcurrencyGroupID: &groupID,
	})
	decodeResponseData(t, setGroup)

	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, int64(1), loaded.ChannelInfo.KeyConcurrencyGroups[entryID])
	loadedAllocation, ok := loaded.ChannelAllocationByPosition(position)
	require.True(t, ok)
	assert.Equal(t, int64(1), loadedAllocation.ConcurrencyGroupID)
	require.NotNil(t, loadedAllocation.ConcurrencyGroupLimit)
	assert.Equal(t, 20, *loadedAllocation.ConcurrencyGroupLimit)
	assert.Equal(t, int64(-1), loadedAllocation.CapacityPoolID())

	// Listing groups reports membership and one sample per group.
	list := postConcurrencyGroupAction(t, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_concurrency_groups"})
	groups := decodeResponseData(t, list)["concurrency_groups"].([]any)
	require.Len(t, groups, 1)
	group := groups[0].(map[string]any)
	assert.Equal(t, "Shared pool", group["name"])
	assert.Equal(t, float64(1), group["assigned_keys"])
	assert.Equal(t, float64(20), group["max_concurrent_requests"])

	// Updating the limit advances the member Key's CAS revision.
	updatedName := "Shared pool v2"
	updatedLimit := []byte("30")
	revision = loaded.ChannelInfo.KeyEntryRevision
	memberRevision := loaded.KeyEntryRevisions[position]
	update := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "update_concurrency_group",
		ExpectedRevision: &revision, GroupID: "1", Name: &updatedName, MaxConcurrentRequests: updatedLimit,
	})
	decodeResponseData(t, update)
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, 30, loaded.ChannelInfo.ConcurrencyGroups[0].MaxConcurrentRequests)
	assert.Greater(t, loaded.KeyEntryRevisions[position], memberRevision, "a group limit change advances member CAS")

	// Deleting a group with members needs explicit confirmation.
	revision = loaded.ChannelInfo.KeyEntryRevision
	unconfirmed := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "delete_concurrency_group", ExpectedRevision: &revision, GroupID: "1",
	})
	assert.NotEqual(t, true, decodeRawSuccess(unconfirmed), "an assigned group needs confirmation")
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.ChannelInfo.ConcurrencyGroups, 1, "the rejected delete persisted nothing")

	revision = loaded.ChannelInfo.KeyEntryRevision
	confirmed := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "delete_concurrency_group", ExpectedRevision: &revision, GroupID: "1", ConfirmAssigned: true,
	})
	decodeResponseData(t, confirmed)
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Empty(t, loaded.ChannelInfo.ConcurrencyGroups)
	assert.Empty(t, loaded.ChannelInfo.KeyConcurrencyGroups, "members return to their own policy")
	deletedAllocation, ok := loaded.ChannelAllocationByPosition(position)
	require.True(t, ok)
	assert.Zero(t, deletedAllocation.ConcurrencyGroupID)
	assert.Equal(t, int64(0), deletedAllocation.CapacityPoolID())

	// Every accepted group action wrote its audit event in the same transaction.
	var audits []model.AuditEventOutbox
	require.NoError(t, model.DB.Where("action = ?", "channel.multi_key_manage").Find(&audits).Error)
	seen := map[string]bool{}
	for _, audit := range audits {
		var params map[string]any
		if common.UnmarshalJsonStr(audit.ParamsJson, &params) != nil {
			continue
		}
		if id, ok := params["id"].(float64); !ok || int(id) != channel.Id {
			continue
		}
		if action, ok := params["action"].(string); ok {
			seen[action] = true
		}
	}
	for _, action := range []string{"create_concurrency_group", "set_key_concurrency_group", "update_concurrency_group", "delete_concurrency_group"} {
		assert.True(t, seen[action], "missing audit for %s", action)
	}
	_ = rootID
}

func decodeRawSuccess(recorder *httptest.ResponseRecorder) any {
	var result map[string]any
	if common.Unmarshal(recorder.Body.Bytes(), &result) != nil {
		return nil
	}
	return result["success"]
}

func TestChannelConcurrencyGroupRejectsInvalidAndKeepsSinglePoolIdentity(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: "invalid-a\ninvalid-b", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	name := "Pool"
	for _, limit := range []string{"0", "-1", "1000001", "1.5", "\"7\""} {
		revision := loaded.ChannelInfo.KeyEntryRevision
		response := postConcurrencyGroupAction(t, MultiKeyManageRequest{
			ChannelId: channel.Id, Action: "create_concurrency_group",
			ExpectedRevision: &revision, Name: &name, MaxConcurrentRequests: []byte(limit),
		})
		assert.NotEqual(t, true, decodeRawSuccess(response), "limit %s must be rejected", limit)
	}
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Empty(t, loaded.ChannelInfo.ConcurrencyGroups)

	// A valid create, then set_key_concurrency on the member Key clears the
	// membership in the same write, so the Key never owns two pools.
	limit := []byte("4")
	revision := loaded.ChannelInfo.KeyEntryRevision
	decodeResponseData(t, postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "create_concurrency_group", ExpectedRevision: &revision, Name: &name, MaxConcurrentRequests: limit,
	}))
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	position := 0
	entryID := loaded.KeyEntryIDStrings[position]
	groupID := "1"
	revision = loaded.ChannelInfo.KeyEntryRevision
	entryRev := loaded.KeyEntryRevisions[position]
	decodeResponseData(t, postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "set_key_concurrency_group",
		ExpectedRevision: &revision, KeyEntryID: entryID, ExpectedRev: &entryRev, ConcurrencyGroupID: &groupID,
	}))
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, int64(1), loaded.ChannelInfo.KeyConcurrencyGroups[entryID])

	revision = loaded.ChannelInfo.KeyEntryRevision
	entryRev = loaded.KeyEntryRevisions[position]
	decodeResponseData(t, postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "set_key_concurrency",
		ExpectedRevision: &revision, KeyEntryID: entryID, ExpectedRev: &entryRev, MaxConcurrentRequests: []byte("2"),
	}))
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Empty(t, loaded.ChannelInfo.KeyConcurrencyGroups, "an independent Key limit replaces the group membership")
	entry, err := model.ChannelKeyEntryByID(channel.Id, channel.KeyEntryIDs[position])
	require.NoError(t, err)
	require.NotNil(t, entry.MaxConcurrentRequests)
	assert.Equal(t, 2, *entry.MaxConcurrentRequests)
	allocation, ok := loaded.ChannelAllocationByPosition(position)
	require.True(t, ok)
	assert.Zero(t, allocation.ConcurrencyGroupID)
	assert.Equal(t, channel.KeyEntryIDs[position], allocation.CapacityPoolID())
	_ = rootID
}
