package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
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
	assert.Equal(t, []any{entryID}, group["member_key_ids"])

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

// newConcurrencyGroupTestChannel seeds one multi-key channel with independent
// limits, so a group assignment can prove it clears the Key's own pool.
func newConcurrencyGroupTestChannel(t *testing.T, keys string) *model.Channel {
	t.Helper()
	_ = setupChannelCreateTest(t)
	common.MemoryCacheEnabled = true
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI, Key: keys, Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: len(strings.Split(keys, "\n"))}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()
	return channel
}

func TestChannelConcurrencyGroupMembershipAndBatchCreate(t *testing.T) {
	channel := newConcurrencyGroupTestChannel(t, "member-a\nmember-b\nmember-c")
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.KeyEntryIDStrings, 3)
	first, second, third := loaded.KeyEntryIDStrings[0], loaded.KeyEntryIDStrings[1], loaded.KeyEntryIDStrings[2]
	position := 0
	entryRev := loaded.KeyEntryRevisions[position]
	limit := "3"
	revision := loaded.ChannelInfo.KeyEntryRevision
	decodeResponseData(t, postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "set_key_concurrency", KeyEntryID: first,
		ExpectedRevision: &revision, ExpectedRev: &entryRev, MaxConcurrentRequests: []byte(limit),
	}))
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.NotNil(t, loaded.KeyEntryConcurrentRequests[loaded.KeyEntryIDs[position]])

	// Creating a group with an explicit membership list clears each member's
	// independent limit and reports the sorted membership back to the editor.
	name := "Batch pool"
	members := []string{first, second}
	firstRevBefore := loaded.KeyEntryRevisions[0]
	listRevision := loaded.ChannelInfo.KeyEntryRevision
	revision = listRevision
	created := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "create_concurrency_group", ExpectedRevision: &revision,
		Name: &name, MaxConcurrentRequests: []byte("10"), KeyEntryIDs: &members,
	})
	createdData := decodeResponseData(t, created)
	assert.Equal(t, "1", createdData["group_id"])
	assert.Equal(t, float64(revision+1), createdData["revision"])
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, int64(1), loaded.ChannelInfo.KeyConcurrencyGroups[first])
	assert.Equal(t, int64(1), loaded.ChannelInfo.KeyConcurrencyGroups[second])
	assert.NotContains(t, loaded.ChannelInfo.KeyConcurrencyGroups, third)
	firstEntry, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[0])
	require.NoError(t, err)
	assert.Nil(t, firstEntry.MaxConcurrentRequests, "group membership replaces the Key's own limit")
	assert.Greater(t, firstEntry.ConfigRevision, firstRevBefore, "membership advances strict CAS")
	list := postConcurrencyGroupAction(t, MultiKeyManageRequest{ChannelId: channel.Id, Action: "get_concurrency_groups"})
	views := decodeResponseData(t, list)["concurrency_groups"].([]any)
	require.Len(t, views, 1)
	view := views[0].(map[string]any)
	assert.Equal(t, float64(2), view["assigned_keys"])
	assert.ElementsMatch(t, []any{first, second}, view["member_key_ids"])

	// Replacing the membership list removes the omitted Key and adds a new one.
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	secondRev := loaded.KeyEntryRevisions[1]
	replacement := []string{second, third}
	updateName := "Batch pool v2"
	revision = loaded.ChannelInfo.KeyEntryRevision
	decodeResponseData(t, postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "update_concurrency_group", ExpectedRevision: &revision,
		GroupID: "1", Name: &updateName, MaxConcurrentRequests: []byte("10"), KeyEntryIDs: &replacement,
	}))
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.NotContains(t, loaded.ChannelInfo.KeyConcurrencyGroups, first)
	assert.Equal(t, int64(1), loaded.ChannelInfo.KeyConcurrencyGroups[second])
	assert.Equal(t, int64(1), loaded.ChannelInfo.KeyConcurrencyGroups[third])
	assert.Greater(t, loaded.KeyEntryRevisions[1], secondRev, "member revision advances with the membership write")

	// An explicit empty list clears the group without deleting it.
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	empty := []string{}
	revision = loaded.ChannelInfo.KeyEntryRevision
	decodeResponseData(t, postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "update_concurrency_group", ExpectedRevision: &revision,
		GroupID: "1", Name: &updateName, MaxConcurrentRequests: []byte("10"), KeyEntryIDs: &empty,
	}))
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Empty(t, loaded.ChannelInfo.KeyConcurrencyGroups)
	require.Len(t, loaded.ChannelInfo.ConcurrencyGroups, 1)

	// Batch create adds each named pool with its own members in one transaction.
	batchGroup := func(groupName, limit string, ids []string) map[string]any {
		return map[string]any{"name": groupName, "max_concurrent_requests": jsonNumber(limit), "key_entry_ids": ids}
	}
	batch := []map[string]any{batchGroup("Pool A", "5", []string{first}), batchGroup("Pool B", "6", []string{second, third})}
	payload := map[string]any{
		"channel_id": channel.Id, "action": "batch_create_concurrency_groups",
		"expected_revision": loaded.ChannelInfo.KeyEntryRevision, "concurrency_groups": batch,
	}
	response := postConcurrencyGroupActionRaw(t, payload)
	batchData := decodeResponseData(t, response)
	assert.Equal(t, float64(loaded.ChannelInfo.KeyEntryRevision+1), batchData["revision"])
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.ChannelInfo.ConcurrencyGroups, 3)
	poolA, poolB := loaded.ChannelInfo.ConcurrencyGroups[1], loaded.ChannelInfo.ConcurrencyGroups[2]
	assert.Equal(t, "Pool A", poolA.Name)
	assert.Equal(t, 5, poolA.MaxConcurrentRequests)
	assert.Equal(t, "Pool B", poolB.Name)
	assert.Equal(t, 6, poolB.MaxConcurrentRequests)
	assert.Equal(t, poolA.ID, loaded.ChannelInfo.KeyConcurrencyGroups[first])
	assert.Equal(t, poolB.ID, loaded.ChannelInfo.KeyConcurrencyGroups[second])
	assert.Equal(t, poolB.ID, loaded.ChannelInfo.KeyConcurrencyGroups[third])

	// Every rejection below leaves the persisted groups and membership intact.
	beforeGroups := loaded.ChannelInfo.ConcurrencyGroups
	beforeMembers := loaded.ChannelInfo.KeyConcurrencyGroups
	rejected := []map[string]any{
		{"channel_id": channel.Id, "action": "batch_create_concurrency_groups", "expected_revision": loaded.ChannelInfo.KeyEntryRevision, "concurrency_groups": nil},
		{"channel_id": channel.Id, "action": "batch_create_concurrency_groups", "expected_revision": loaded.ChannelInfo.KeyEntryRevision, "concurrency_groups": []map[string]any{batchGroup("Dup", "1", nil), batchGroup("Dup", "1", nil)}},
		{"channel_id": channel.Id, "action": "batch_create_concurrency_groups", "expected_revision": loaded.ChannelInfo.KeyEntryRevision, "concurrency_groups": []map[string]any{batchGroup("Pool A", "1", nil)}},
		{"channel_id": channel.Id, "action": "batch_create_concurrency_groups", "expected_revision": loaded.ChannelInfo.KeyEntryRevision, "concurrency_groups": []map[string]any{batchGroup("Pool C", "1", []string{first}), batchGroup("Pool D", "1", []string{first})}},
		{"channel_id": channel.Id, "action": "batch_create_concurrency_groups", "expected_revision": loaded.ChannelInfo.KeyEntryRevision, "concurrency_groups": []map[string]any{batchGroup("Pool E", "0", nil)}},
	}
	tooMany := make([]map[string]any, 0, model.MaxChannelConcurrencyGroups)
	for i := range model.MaxChannelConcurrencyGroups {
		tooMany = append(tooMany, batchGroup("Overflow "+strconv.Itoa(i), "1", nil))
	}
	rejected = append(rejected, map[string]any{"channel_id": channel.Id, "action": "batch_create_concurrency_groups", "expected_revision": loaded.ChannelInfo.KeyEntryRevision, "concurrency_groups": tooMany})
	for i, payload := range rejected {
		response := postConcurrencyGroupActionRaw(t, payload)
		assert.NotEqual(t, true, decodeRawSuccess(response), "rejection %d must fail", i)
	}
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, beforeGroups, loaded.ChannelInfo.ConcurrencyGroups)
	assert.Equal(t, beforeMembers, loaded.ChannelInfo.KeyConcurrencyGroups)

	// A create with append_keys inserts the new credentials inside the same
	// transaction and places them directly in the new group.
	appendMembers := []string{}
	appendName := "Appended pool"
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	appendPayload := map[string]any{
		"channel_id": channel.Id, "action": "create_concurrency_group",
		"expected_revision": loaded.ChannelInfo.KeyEntryRevision,
		"name":              appendName, "max_concurrent_requests": 7,
		"append_keys":   []map[string]any{{"key": "fresh-key-1"}, {"key": "fresh-key-2"}},
		"key_entry_ids": appendMembers,
	}
	response = postConcurrencyGroupActionRaw(t, appendPayload)
	decodeResponseData(t, response)
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.ChannelInfo.ConcurrencyGroups, 4)
	appended := loaded.ChannelInfo.ConcurrencyGroups[3]
	assert.Equal(t, "Appended pool", appended.Name)
	assert.GreaterOrEqual(t, len(loaded.KeyEntryIDStrings), 5)
	entryCount := map[string]int{}
	for _, entryID := range loaded.KeyEntryIDStrings {
		entryCount[entryID] = 0
	}
	for _, rawID := range loaded.KeyEntryIDStrings {
		if groupID := loaded.ChannelInfo.KeyConcurrencyGroups[rawID]; groupID == appended.ID {
			entryCount[rawID] = 1
		}
	}
	assert.Equal(t, 2, slicesCount(entryCount, 1), "both appended credentials join the new group")
	fresh, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[len(loaded.KeyEntryIDs)-1])
	require.NoError(t, err)
	assert.Contains(t, []string{"fresh-key-1", "fresh-key-2"}, fresh.Key)
	assert.Equal(t, appended.ID, loaded.ChannelInfo.KeyConcurrencyGroups[strconv.FormatInt(fresh.Id, 10)])

	// Updating a group with append_keys adds credentials straight into it.
	updateAppend := "Updated pool"
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	updatePayload := map[string]any{
		"channel_id": channel.Id, "action": "update_concurrency_group",
		"expected_revision": loaded.ChannelInfo.KeyEntryRevision,
		"group_id":          strconv.FormatInt(poolA.ID, 10), "name": updateAppend, "max_concurrent_requests": 5,
		"append_keys": []map[string]any{{"key": "fresh-key-3"}},
	}
	response = postConcurrencyGroupActionRaw(t, updatePayload)
	decodeResponseData(t, response)
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	createdEntry, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[len(loaded.KeyEntryIDs)-1])
	require.NoError(t, err)
	assert.Equal(t, "fresh-key-3", createdEntry.Key)
	assert.Equal(t, poolA.ID, loaded.ChannelInfo.KeyConcurrencyGroups[strconv.FormatInt(createdEntry.Id, 10)])

	// Batch create with per-row append_keys places each row's new credentials
	// straight into that specific created pool in the same transaction.
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	perRowBatch := map[string]any{
		"channel_id": channel.Id, "action": "batch_create_concurrency_groups",
		"expected_revision": loaded.ChannelInfo.KeyEntryRevision,
		"concurrency_groups": []map[string]any{
			{"name": "Row Append 1", "max_concurrent_requests": 4, "append_keys": []map[string]any{{"key": "row-key-1"}}},
			{"name": "Row Append 2", "max_concurrent_requests": 8, "append_keys": []map[string]any{{"key": "row-key-2"}}},
		},
	}
	response = postConcurrencyGroupActionRaw(t, perRowBatch)
	decodeResponseData(t, response)
	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(loaded.ChannelInfo.ConcurrencyGroups), 6)
	rowGroup1 := loaded.ChannelInfo.ConcurrencyGroups[len(loaded.ChannelInfo.ConcurrencyGroups)-2]
	rowGroup2 := loaded.ChannelInfo.ConcurrencyGroups[len(loaded.ChannelInfo.ConcurrencyGroups)-1]
	entry1, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[len(loaded.KeyEntryIDs)-2])
	require.NoError(t, err)
	entry2, err := model.ChannelKeyEntryByID(channel.Id, loaded.KeyEntryIDs[len(loaded.KeyEntryIDs)-1])
	require.NoError(t, err)
	assert.Equal(t, "row-key-1", entry1.Key)
	assert.Equal(t, "row-key-2", entry2.Key)
	assert.Equal(t, rowGroup1.ID, loaded.ChannelInfo.KeyConcurrencyGroups[strconv.FormatInt(entry1.Id, 10)])
	assert.Equal(t, rowGroup2.ID, loaded.ChannelInfo.KeyConcurrencyGroups[strconv.FormatInt(entry2.Id, 10)])
}

func slicesCount(values map[string]int, want int) int {
	count := 0
	for _, value := range values {
		if value == want {
			count++
		}
	}
	return count
}

func postConcurrencyGroupActionRaw(t *testing.T, payload any) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	body, err := common.Marshal(payload)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	ManageMultiKeys(c)
	return recorder
}

func jsonNumber(raw string) any {
	value, err := strconv.Atoi(raw)
	if err != nil {
		return raw
	}
	return value
}
