package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPinnedTaskPluginChannelTypesUsesPinnedGenerationIndex(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(channelSelectTaskPluginSource("legacy-select", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	types, keys := pinnedTaskPluginIdentities(c, "legacy-select")
	assert.Equal(t, []int{constant.ChannelTypeKling}, types)
	assert.Equal(t, []string{"legacy-select"}, keys)
	types, keys = pinnedTaskPluginIdentities(c, "another-plugin")
	assert.Empty(t, types)
	assert.Empty(t, keys)
	types, keys = pinnedTaskPluginIdentities(nil, "legacy-select")
	assert.Empty(t, types)
	assert.Empty(t, keys)
}

func TestPinnedTaskPluginChannelTypesLeavesGenericChannelsKeyed(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(channelSelectTaskPluginSource("generic-select", constant.ChannelTypeTaskPlugin), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	types, keys := pinnedTaskPluginIdentities(c, "generic-select")
	assert.Empty(t, types)
	assert.Equal(t, []string{"generic-select"}, keys)
}

func TestPinnedTaskPluginChannelTypesIncludesSharedEndpointProviders(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(channelSelectEndpointPluginSource("gemini-select", constant.ChannelTypeGemini), jsplugin.Options{})
	require.NoError(t, err)
	_, err = registry.Register(channelSelectEndpointPluginSource("vertex-select", constant.ChannelTypeVertexAi), jsplugin.Options{})
	require.NoError(t, err)
	candidates := registry.Generation().LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     candidates[0].Plugin,
	})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
		Generation: registry.Generation(),
		Plugin:     candidates[0].Plugin,
		Protocol:   candidates[0].Protocol,
		Operation:  candidates[0].Operation,
		Model:      "task-model",
		Candidates: candidates,
	})

	AppendTaskPluginIdentityFilter(c, candidates[0].Plugin.Meta.Key)
	filters := GetChannelConstraints(c).Filters
	require.Len(t, filters, 1)
	assert.Equal(t, []int{constant.ChannelTypeGemini, constant.ChannelTypeVertexAi}, filters[0].TaskPluginChannelTypes)
	assert.Equal(t, []string{"gemini-select", "vertex-select"}, filters[0].TaskPluginKeys)
}

func channelSelectTaskPluginSource(key string, channelType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  %s
  models: ["task-model"],
  fetchMode: "per_task",
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`, key, key, channelSelectChannelTypesField(channelType))
}

func channelSelectEndpointPluginSource(key string, channelType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  %s
  models: ["task-model"],
  fetchMode: "per_task",
  protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
export const protocols = {openai_responses: {
  decodeRequest: function(ctx) { return {kind: "submit", model: "task-model", requestBody: ctx.body.value}; },
  renderEvents: function() { return {events: [], state: null, done: false}; },
  renderFinal: function() { return {output: []}; },
}};
`, key, key, channelSelectChannelTypesField(channelType))
}

func channelSelectChannelTypesField(channelType int) string {
	if channelType <= 0 || channelType == constant.ChannelTypeTaskPlugin {
		return ""
	}
	return fmt.Sprintf("channelTypes: [%d],", channelType)
}

func TestPinnedTaskPluginChannelTypesIncludesCompatibleTypes(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(channelSelectCompatiblePluginSource("sora-select", constant.ChannelTypeSora, constant.ChannelTypeOpenAI), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	types, keys := pinnedTaskPluginIdentities(c, "sora-select")
	assert.Equal(t, []int{constant.ChannelTypeSora, constant.ChannelTypeOpenAI}, types)
	assert.Equal(t, []string{"sora-select"}, keys)
}

func channelSelectCompatiblePluginSource(key string, channelType, compatibleType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  channelTypes: [%d, %d],
  models: ["task-model"],
  fetchMode: "per_task",
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`, key, key, channelType, compatibleType)
}

func TestModelKeyRouteKeyWeightTierShares(t *testing.T) {
	require.NoError(t, i18n.Init())
	db := setupChannelSelectAutoGroupsTest(t)
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousLogDB := common.IsMasterNode, model.LOG_DB
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	common.IsMasterNode = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	require.NoError(t, model.InitLogDB())
	common.IsMasterNode = previousMaster
	t.Cleanup(func() {
		common.SetMainDatabaseType(previousMainType)
		common.IsMasterNode = false
		require.NoError(t, model.InitLogDB())
		model.LOG_DB = previousLogDB
		common.SetLogDatabaseType(previousLogType)
	})
	require.NoError(t, db.AutoMigrate(&model.ModelChannelPriority{}, &model.ModelKeyRoute{}, &model.SystemTask{}))
	const modelName = "weighted-tier-model"
	create := func(id int, keys int) *model.Channel {
		credentials := make([]string, keys)
		for i := range credentials {
			credentials[i] = fmt.Sprintf("weighted-credential-%d-%d", id, i)
		}
		weight := uint(100)
		channel := &model.Channel{
			Id: id, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
			Name: fmt.Sprintf("weighted-channel-%d", id), Key: strings.Join(credentials, "\n"),
			Models: modelName, Group: "default", Weight: &weight,
			ChannelInfo: model.ChannelInfo{IsMultiKey: keys > 1, MultiKeySize: keys},
		}
		require.NoError(t, db.Create(channel).Error)
		require.NoError(t, model.CreateChannelKeyEntries(db, channel))
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", id).Update("channel_info", channel.ChannelInfo).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: modelName, ChannelId: id, Enabled: true, Weight: 100}).Error)
		return channel
	}
	a := create(9401, 2)
	b := create(9402, 1)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	order, err := model.GetModelKeyRouteOrder(modelName, "default")
	require.NoError(t, err)
	_, err = model.SaveModelKeyRouteOrder(modelName, "default", order.Revision, []int64{a.KeyEntryIDs[0], a.KeyEntryIDs[1], b.KeyEntryIDs[0]})
	require.NoError(t, err)
	priority := int64(7)
	one := uint(1)
	three := uint(3)
	order, err = model.GetModelKeyRouteOrder(modelName, "default")
	require.NoError(t, err)
	_, err = model.SaveModelKeyRouteSettings(modelName, "default", order.Revision, a.KeyEntryIDs[0], &priority, &one)
	require.NoError(t, err)
	order, err = model.GetModelKeyRouteOrder(modelName, "default")
	require.NoError(t, err)
	_, err = model.SaveModelKeyRouteSettings(modelName, "default", order.Revision, a.KeyEntryIDs[1], &priority, &three)
	require.NoError(t, err)
	order, err = model.GetModelKeyRouteOrder(modelName, "default")
	require.NoError(t, err)
	_, err = model.SaveModelKeyRouteSettings(modelName, "default", order.Revision, b.KeyEntryIDs[0], &priority, nil)
	require.NoError(t, err)
	require.NoError(t, model.ReloadChannelCache(t.Context()))

	previousDraw := keyRouteDraw
	t.Cleanup(func() { keyRouteDraw = previousDraw })
	selectFor := func(wantDraws int, draws ...uint64) int64 {
		i := 0
		keyRouteDraw = func(n uint64) uint64 {
			value := draws[i]
			i++
			require.Less(t, value, n)
			return value
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Set("id", 77)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		selected, _, selectErr := SelectChannelForRequest(c, modelName, &RetryParam{Ctx: c, TokenGroup: "default", ModelName: modelName})
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		require.Equal(t, wantDraws, i)
		return RequestPolicy(c).KeyRouteEntryID
	}
	// All positive-weight Keys in the top priority tier share one global
	// weighted draw: a[0]=1, a[1]=3, b[0]=1 (total=5).
	assert.Equal(t, a.KeyEntryIDs[0], selectFor(1, 0), "draw 0 picks A's first Key (weight 1)")
	assert.Equal(t, a.KeyEntryIDs[1], selectFor(1, 1), "draw 1 picks A's heavier Key (weight 3)")
	assert.Equal(t, a.KeyEntryIDs[1], selectFor(1, 3), "draw 3 stays on A's heavier Key (weight 3)")
	assert.Equal(t, b.KeyEntryIDs[0], selectFor(1, 4), "draw 4 picks B's Key (weight 1)")

	// Equal positive weights (including default weight 1) across multiple
	// channels and multiple Keys must draw evenly across every Key instead of
	// locking onto the first Key of each channel.
	eqA := create(9404, 2)
	eqB := create(9405, 2)
	for _, ch := range []*model.Channel{eqA, eqB} {
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", ch.Id).Update("models", "equal-weight-model").Error)
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "equal-weight-model", ChannelId: ch.Id, Enabled: true, Weight: 100}).Error)
	}
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	eqOrder, err := model.GetModelKeyRouteOrder("equal-weight-model", "default")
	require.NoError(t, err)
	eqIDs := []int64{eqA.KeyEntryIDs[0], eqA.KeyEntryIDs[1], eqB.KeyEntryIDs[0], eqB.KeyEntryIDs[1]}
	_, err = model.SaveModelKeyRouteOrder("equal-weight-model", "default", eqOrder.Revision, eqIDs)
	require.NoError(t, err)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	selectEqual := func(draw uint64) int64 {
		called := 0
		keyRouteDraw = func(n uint64) uint64 {
			called++
			require.Equal(t, uint64(4), n)
			return draw
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Set("id", 77)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		selected, _, selectErr := SelectChannelForRequest(c, "equal-weight-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "equal-weight-model"})
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		require.Equal(t, 1, called)
		return RequestPolicy(c).KeyRouteEntryID
	}
	assert.Equal(t, eqA.KeyEntryIDs[0], selectEqual(0), "equal-weight draw 0 picks eqA[0]")
	assert.Equal(t, eqA.KeyEntryIDs[1], selectEqual(1), "equal-weight draw 1 picks eqA[1]")
	assert.Equal(t, eqB.KeyEntryIDs[0], selectEqual(2), "equal-weight draw 2 picks eqB[0]")
	assert.Equal(t, eqB.KeyEntryIDs[1], selectEqual(3), "equal-weight draw 3 picks eqB[1]")

	// Within one channel, an explicit zero weight stays out of the first draw
	// and only comes back after the positive-weight keys were tried.
	oneChannel := create(9403, 2)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "zero-weight-model", ChannelId: oneChannel.Id, Enabled: true, Weight: 100}).Error)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", oneChannel.Id).Update("models", "zero-weight-model").Error)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	zeroOrder, err := model.GetModelKeyRouteOrder("zero-weight-model", "default")
	require.NoError(t, err)
	_, err = model.SaveModelKeyRouteOrder("zero-weight-model", "default", zeroOrder.Revision, []int64{oneChannel.KeyEntryIDs[1], oneChannel.KeyEntryIDs[0]})
	require.NoError(t, err)
	zeroOrder, err = model.GetModelKeyRouteOrder("zero-weight-model", "default")
	require.NoError(t, err)
	oneWeight := uint(1)
	zeroWeight := uint(0)
	_, err = model.SaveModelKeyRouteSettings("zero-weight-model", "default", zeroOrder.Revision, oneChannel.KeyEntryIDs[1], &priority, &zeroWeight)
	require.NoError(t, err)
	zeroOrder, err = model.GetModelKeyRouteOrder("zero-weight-model", "default")
	require.NoError(t, err)
	_, err = model.SaveModelKeyRouteSettings("zero-weight-model", "default", zeroOrder.Revision, oneChannel.KeyEntryIDs[0], &priority, &oneWeight)
	require.NoError(t, err)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	zeroSelect := func(tried []int64, draws ...uint64) int64 {
		i := 0
		keyRouteDraw = func(n uint64) uint64 {
			value := draws[i]
			i++
			require.Less(t, value, n)
			return value
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Set("id", 77)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		RequestPolicy(c).TriedKeyEntryIDs = tried
		selected, _, selectErr := SelectChannelForRequest(c, "zero-weight-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "zero-weight-model"})
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		return RequestPolicy(c).KeyRouteEntryID
	}
	assert.Equal(t, oneChannel.KeyEntryIDs[0], zeroSelect(nil, 0), "the positive-weight key is the only first draw")
	assert.Equal(t, oneChannel.KeyEntryIDs[1], zeroSelect([]int64{oneChannel.KeyEntryIDs[0]}), "the zero-weight key is tried after the positive ones are exhausted")
}

func TestSharedType61IdentityFilterContainsAllCandidateKeys(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		_, err := registry.Register(channelSelectEndpointPluginSource(key, 0), jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: candidates[0].Plugin, Candidates: candidates})
	AppendTaskPluginIdentityFilter(c, "alpha")
	filters := GetChannelConstraints(c).Filters
	require.Len(t, filters, 1)
	assert.Equal(t, "alpha", filters[0].TaskPluginKey)
	assert.Equal(t, []string{"alpha", "beta"}, filters[0].TaskPluginKeys)
	assert.Empty(t, filters[0].TaskPluginChannelTypes)
}

func TestSharedNativeRouteIdentityFilterContainsAllCandidateKeys(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"route-alpha", "route-beta"} {
		_, err := registry.Register(fmt.Sprintf(`
export const meta = {apiVersion: 1, key: %q, name: %q, version: "1.0.0", author: {name: "Test"}, models: ["task-model"], fetchMode: "per_task",
	routes: [{method: "POST", path: "/probe/v1/jobs", type: "submit", decode: "decode", render: "render"}]};
export const native = {decode() { return {}; }, render() { return {}; }};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, key, key), jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupDeclaredRoutes("POST", "/probe/v1/jobs")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Generation: generation, Plugin: candidates[0].Plugin, Route: candidates[0].Route, Candidates: candidates})
	AppendTaskPluginIdentityFilter(c, "route-alpha")
	filters := GetChannelConstraints(c).Filters
	require.Len(t, filters, 1)
	assert.Equal(t, "route-alpha", filters[0].TaskPluginKey)
	assert.Equal(t, []string{"route-alpha", "route-beta"}, filters[0].TaskPluginKeys)
}
