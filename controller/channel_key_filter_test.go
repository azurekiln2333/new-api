package controller

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMultiKeyStatusConcurrencyGroupFilter covers the optional
// concurrency_group_filter on get_key_status: omitted or empty reads every Key,
// "none" reads ungrouped Keys, a group id reads that group's members, the
// filter intersects with the status filter, and the channel-wide statistics
// stay the same whatever the filter keeps.
func TestMultiKeyStatusReadConcurrencyGroupFilter(t *testing.T) {
	_ = setupChannelCreateTest(t)
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	channel := &model.Channel{Name: t.Name(), Type: constant.ChannelTypeOpenAI,
		Key: "filter-a\nfilter-b\nfilter-c\nfilter-d", Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 4}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, channel.Delete()) })
	model.InitChannelCache()

	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.KeyEntryIDStrings, 4)
	entryA, entryB, entryC, entryD := loaded.KeyEntryIDStrings[0], loaded.KeyEntryIDStrings[1], loaded.KeyEntryIDStrings[2], loaded.KeyEntryIDStrings[3]

	// Create one group and assign the first two Keys to it, so the fixture has
	// grouped Keys, ungrouped Keys, one manually disabled Key and one Key that
	// is both grouped and disabled.
	createName := "Filter pool"
	create := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "create_concurrency_group", ExpectedRevision: &loaded.ChannelInfo.KeyEntryRevision,
		Name: &createName, MaxConcurrentRequests: []byte("10"),
		KeyEntryIDs: &[]string{entryA, entryB},
	})
	decodeResponseData(t, create)

	loaded, err = model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Len(t, loaded.ChannelInfo.ConcurrencyGroups, 1)
	groupID := strconv.FormatInt(loaded.ChannelInfo.ConcurrencyGroups[0].ID, 10)
	require.NotEmpty(t, groupID)

	positionC := 2
	disable := postConcurrencyGroupAction(t, MultiKeyManageRequest{
		ChannelId: channel.Id, Action: "disable_key", KeyIndex: &positionC,
	})
	decodeResponseData(t, disable)

	// listKeys reads one page of the status list and reports the ids it shows.
	listKeys := func(t *testing.T, groupFilter string, status *int) (ids []string, data map[string]any) {
		t.Helper()
		data = decodeResponseData(t, postConcurrencyGroupAction(t, MultiKeyManageRequest{
			ChannelId: channel.Id, Action: "get_key_status", Page: 1, PageSize: 100,
			Status: status, ConcurrencyGroupFilter: groupFilter,
		}))
		require.Contains(t, data, "keys")
		if data["keys"] == nil {
			require.EqualValues(t, 0, data["total"])
			return nil, data
		}
		keys := data["keys"].([]any)
		ids = make([]string, 0, len(keys))
		for _, raw := range keys {
			ids = append(ids, raw.(map[string]any)["id"].(string))
		}
		return ids, data
	}

	// The channel-wide statistics and the unfiltered page are the baseline the
	// filtered calls must not change.
	allIDs, baseline := listKeys(t, "", nil)
	assert.ElementsMatch(t, []string{entryA, entryB, entryC, entryD}, allIDs)
	assert.EqualValues(t, 3, baseline["enabled_count"])
	assert.EqualValues(t, 1, baseline["manual_disabled_count"])
	assert.EqualValues(t, 0, baseline["auto_disabled_count"])
	assert.EqualValues(t, 4, baseline["total"])

	t.Run("omitted filter reads every Key", func(t *testing.T) {
		ids, data := listKeys(t, "", nil)
		assert.ElementsMatch(t, allIDs, ids)
		assert.EqualValues(t, baseline["enabled_count"], data["enabled_count"])
	})

	t.Run("none reads only ungrouped Keys", func(t *testing.T) {
		ids, data := listKeys(t, "none", nil)
		assert.ElementsMatch(t, []string{entryC, entryD}, ids)
		assert.EqualValues(t, 2, data["total"])
		assert.EqualValues(t, baseline["enabled_count"], data["enabled_count"], "statistics stay channel-wide")
		assert.EqualValues(t, baseline["manual_disabled_count"], data["manual_disabled_count"])
	})

	t.Run("a group id reads that group only", func(t *testing.T) {
		ids, data := listKeys(t, groupID, nil)
		assert.ElementsMatch(t, []string{entryA, entryB}, ids)
		assert.EqualValues(t, 2, data["total"])
		assert.EqualValues(t, baseline["enabled_count"], data["enabled_count"])
	})

	t.Run("the group filter intersects with the status filter", func(t *testing.T) {
		enabled := 1
		ids, data := listKeys(t, groupID, &enabled)
		assert.ElementsMatch(t, []string{entryA, entryB}, ids)
		assert.EqualValues(t, 2, data["total"])

		ids, data = listKeys(t, "none", &enabled)
		assert.ElementsMatch(t, []string{entryD}, ids, "the ungrouped disabled Key is excluded by status")
		assert.EqualValues(t, 1, data["total"])

		disabled := 2
		ids, data = listKeys(t, "none", &disabled)
		assert.ElementsMatch(t, []string{entryC}, ids)
		assert.EqualValues(t, 1, data["total"])

		ids, _ = listKeys(t, groupID, &disabled)
		assert.Empty(t, ids, "no grouped Key is manually disabled")
	})

	t.Run("an unknown group id matches nothing", func(t *testing.T) {
		ids, data := listKeys(t, "9999", nil)
		assert.Empty(t, ids, "a stale filter must not fall back to every Key")
		assert.EqualValues(t, 0, data["total"])
		assert.EqualValues(t, baseline["enabled_count"], data["enabled_count"])
	})

	t.Run("pagination follows the filtered list", func(t *testing.T) {
		var pageData map[string]any
		var pageIDs []string
		for page := 1; page <= 2; page++ {
			pageData = decodeResponseData(t, postConcurrencyGroupAction(t, MultiKeyManageRequest{
				ChannelId: channel.Id, Action: "get_key_status", Page: page, PageSize: 1, ConcurrencyGroupFilter: groupID,
			}))
			keys := pageData["keys"].([]any)
			require.Len(t, keys, 1)
			pageIDs = append(pageIDs, keys[0].(map[string]any)["id"].(string))
		}
		assert.ElementsMatch(t, []string{entryA, entryB}, pageIDs)
		assert.EqualValues(t, 2, pageData["total"])
		assert.EqualValues(t, 2, pageData["total_pages"])
		assert.EqualValues(t, baseline["enabled_count"], pageData["enabled_count"])
	})
}
