package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/samber/hot"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const affinityKeyRouteModel = "affinity-key-route-model"

type affinityKeyRouteWorld struct {
	channel *model.Channel
}

// newAffinityKeyRouteWorld creates one multi-Key channel serving a routed model
// with equal-priority, equal-weight Keys. Draws are injected per request, so
// every window's Key is deterministic instead of probabilistic.
func newAffinityKeyRouteWorld(t *testing.T, keys int) *affinityKeyRouteWorld {
	t.Helper()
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

	credentials := make([]string, keys)
	for i := range credentials {
		credentials[i] = fmt.Sprintf("affinity-key-%d", i)
	}
	weight := uint(100)
	channel := &model.Channel{
		Id: 9601, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		Name: "affinity-key-channel", Key: strings.Join(credentials, "\n"),
		Models: affinityKeyRouteModel, Group: "default", Weight: &weight,
		ChannelInfo: model.ChannelInfo{IsMultiKey: keys > 1, MultiKeySize: keys},
	}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, model.CreateChannelKeyEntries(db, channel))
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("channel_info", channel.ChannelInfo).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: affinityKeyRouteModel, ChannelId: channel.Id, Enabled: true, Weight: 100}).Error)
	require.NoError(t, model.ReloadChannelCache(t.Context()))

	previousDraw := keyRouteDraw
	previousAffinity := *operation_setting.GetChannelAffinitySetting()
	t.Cleanup(func() {
		keyRouteDraw = previousDraw
		*operation_setting.GetChannelAffinitySetting() = previousAffinity
	})
	return &affinityKeyRouteWorld{channel: channel}
}

// saveRoute replaces the saved Key order; priorities and weights are optional
// per-entry settings applied through the console API so effective values match
// what an administrator can configure.
func (world *affinityKeyRouteWorld) saveRoute(t *testing.T, entryIDs []int64, priorities []int64, weights []int64) {
	t.Helper()
	order, err := model.GetModelKeyRouteOrder(affinityKeyRouteModel, "default")
	require.NoError(t, err)
	_, err = model.SaveModelKeyRouteOrder(affinityKeyRouteModel, "default", order.Revision, entryIDs)
	require.NoError(t, err)
	for i, entryID := range entryIDs {
		var priority *int64
		var weight *uint
		if priorities != nil {
			priority = &priorities[i]
		}
		if weights != nil {
			value := uint(weights[i])
			weight = &value
		}
		if priority == nil && weight == nil {
			continue
		}
		order, err = model.GetModelKeyRouteOrder(affinityKeyRouteModel, "default")
		require.NoError(t, err)
		_, err = model.SaveModelKeyRouteSettings(affinityKeyRouteModel, "default", order.Revision, entryID, priority, weight)
		require.NoError(t, err)
	}
	require.NoError(t, model.ReloadChannelCache(t.Context()))
}

func (world *affinityKeyRouteWorld) enableAffinity(mode string, threshold int) {
	*operation_setting.GetChannelAffinitySetting() = operation_setting.ChannelAffinitySetting{
		Enabled: true, DefaultTTLSeconds: 60, MaxEntries: 100, SwitchOnSuccess: true,
		RetryAvoidFailedChannels: true, FailureThreshold: threshold,
		Rules: []operation_setting.ChannelAffinityRule{{
			Name: "affinity-key-" + mode, ModelRegex: []string{"^" + affinityKeyRouteModel + "$"}, SessionMode: mode,
			KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
		}},
	}
}

func (world *affinityKeyRouteWorld) request(t *testing.T, session string, draw *uint64) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("X-Session", session)
	c.Set("id", 77)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	if draw != nil {
		value := *draw
		keyRouteDraw = func(n uint64) uint64 {
			require.Less(t, value, n)
			return value
		}
	}
	t.Cleanup(func() { ClearCurrentChannelAffinityCache(c) })
	return c
}

func (world *affinityKeyRouteWorld) selectFirst(t *testing.T, c *gin.Context) *model.Channel {
	t.Helper()
	selected, _, selectErr := SelectChannelForRequest(c, affinityKeyRouteModel, &RetryParam{Ctx: c, TokenGroup: "default", ModelName: affinityKeyRouteModel})
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	return selected
}

// bindSelectedKey mirrors the distributor's setup step: the selected allocation
// is copied into the attempt context so affinity records the exact Key used.
func bindSelectedKey(t *testing.T, c *gin.Context, channel *model.Channel) {
	t.Helper()
	state := RequestPolicy(c)
	entryID := state.KeyRouteEntryID
	index := slices.Index(channel.KeyEntryIDs, entryID)
	if entryID > 0 && index >= 0 {
		allocation, ok := channel.ChannelAllocationByPosition(index)
		require.True(t, ok)
		common.SetContextKey(c, constant.ContextKeyChannelAllocation, allocation)
		common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, index)
	}
	state.BeginAttempt(channel, "default")
}

// firstRequest performs the first turn of a window: the Key route draw picks a
// Key, and a successful turn binds (channel, Key) to the session.
func (world *affinityKeyRouteWorld) firstRequest(t *testing.T, session string, draw *uint64) (*gin.Context, int64) {
	t.Helper()
	c := world.request(t, session, draw)
	selected := world.selectFirst(t, c)
	bindSelectedKey(t, c, selected)
	entryID := RequestPolicy(c).KeyRouteEntryID
	require.Positive(t, entryID)
	MarkRequestPolicySuccess(c, nil)
	RecordChannelAffinity(c, selected.Id)
	return c, entryID
}

func TestChannelAffinityKeyPinningAcrossWindows(t *testing.T) {
	for _, mode := range []string{"prefer", "strict"} {
		t.Run(mode, func(t *testing.T) {
			world := newAffinityKeyRouteWorld(t, 3)
			world.saveRoute(t, world.channel.KeyEntryIDs, nil, nil)
			world.enableAffinity(mode, 2)

			// Every window draws its own Key on its first turn, then keeps it.
			for draw, entryID := range world.channel.KeyEntryIDs {
				value := uint64(draw)
				session := fmt.Sprintf("window-%d", draw)
				first, bound := world.firstRequest(t, session, &value)
				assert.Equal(t, entryID, bound)
				assert.Equal(t, world.channel.Id, world.selectFirst(t, first).Id)
				recorded, found := GetPreferredKeyEntryByAffinity(first)
				require.True(t, found)
				assert.Equal(t, entryID, recorded)

				for turn := range 3 {
					next := world.request(t, session, nil)
					reused := world.selectFirst(t, next)
					assert.Equal(t, world.channel.Id, reused.Id)
					assert.Equal(t, entryID, RequestPolicy(next).KeyRouteEntryID, "turn %d keeps the window Key", turn)
					bindSelectedKey(t, next, reused)
					MarkRequestPolicySuccess(next, nil)
					RecordChannelAffinity(next, reused.Id)
				}
			}
		})
	}
}

func TestChannelAffinityKeyPinningFailsOverAndSwitchesOnSuccess(t *testing.T) {
	world := newAffinityKeyRouteWorld(t, 2)
	world.saveRoute(t, world.channel.KeyEntryIDs, nil, nil)
	world.enableAffinity("prefer", 2)

	_, boundID := world.firstRequest(t, "failover-window", common.GetPointer(uint64(0)))
	require.Equal(t, world.channel.KeyEntryIDs[0], boundID)

	// The failed allocation is excluded for the rest of the request, so the
	// same window moves to the other eligible Key instead of replaying it.
	failing := world.request(t, "failover-window", nil)
	RequestPolicy(failing).TriedKeyEntryIDs = []int64{boundID}
	world.selectFirst(t, failing)
	assert.Equal(t, world.channel.KeyEntryIDs[1], RequestPolicy(failing).KeyRouteEntryID, "a tried Key is excluded and the session moves on")

	// FailureThreshold releases both bindings; a successful fallback with
	// SwitchOnSuccess then rebinds the window to the Key that succeeded.
	for range 2 {
		attempt := world.request(t, "failover-window", nil)
		RequestPolicy(attempt).BeginAttempt(world.channel, "default")
		RecordChannelFailure(attempt)
		if state := RequestPolicy(attempt); state.AffinityReleased {
			break
		}
	}
	_, found := GetPreferredKeyEntryByAffinity(world.request(t, "failover-window", nil))
	assert.False(t, found, "the failure threshold unbinds the companion Key")

	fallback := world.request(t, "failover-window", nil)
	// The window's Key still holds the top Priority tier; the request-level
	// exclusion forces the fallback to the other eligible Key.
	RequestPolicy(fallback).TriedKeyEntryIDs = []int64{boundID}
	fallbackSelected := world.selectFirst(t, fallback)
	require.Equal(t, world.channel.KeyEntryIDs[1], RequestPolicy(fallback).KeyRouteEntryID)
	bindSelectedKey(t, fallback, fallbackSelected)
	MarkRequestPolicySuccess(fallback, nil)
	RecordChannelAffinity(fallback, fallbackSelected.Id)
	rebound, found := GetPreferredKeyEntryByAffinity(fallback)
	require.True(t, found)
	assert.Equal(t, world.channel.KeyEntryIDs[1], rebound, "SwitchOnSuccess rebinds the window to the Key that succeeded")
}

func TestChannelAffinityKeyPinningFollowsAdministratorPriority(t *testing.T) {
	world := newAffinityKeyRouteWorld(t, 2)
	world.saveRoute(t, world.channel.KeyEntryIDs, nil, nil)
	world.enableAffinity("prefer", 2)

	_, boundID := world.firstRequest(t, "priority-window", common.GetPointer(uint64(0)))
	require.Equal(t, world.channel.KeyEntryIDs[0], boundID)

	// The administrator raises the other Key into a higher Priority tier.
	world.saveRoute(t, world.channel.KeyEntryIDs, []int64{10, 20}, nil)
	next := world.request(t, "priority-window", nil)
	world.selectFirst(t, next)
	assert.Equal(t, world.channel.KeyEntryIDs[1], RequestPolicy(next).KeyRouteEntryID, "a preferred session follows the new top-priority Key")
	assert.True(t, slices.ContainsFunc(RequestPolicy(next).Events(), func(event PolicyEvent) bool {
		return event.Decision.Action == "skip_affinity"
	}), "a displaced preferred binding records skip_affinity")
}

func TestChannelAffinityKeyPinningDisabledKeyYields(t *testing.T) {
	world := newAffinityKeyRouteWorld(t, 2)
	world.saveRoute(t, world.channel.KeyEntryIDs, nil, nil)
	world.enableAffinity("strict", 2)

	_, boundID := world.firstRequest(t, "disabled-key-window", common.GetPointer(uint64(0)))
	require.Equal(t, world.channel.KeyEntryIDs[0], boundID)

	require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("id = ?", boundID).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	next := world.request(t, "disabled-key-window", nil)
	world.selectFirst(t, next)
	assert.Equal(t, world.channel.KeyEntryIDs[1], RequestPolicy(next).KeyRouteEntryID, "a disabled Key yields to the other eligible Key")
}

func TestChannelAffinityKeyPinningWithoutSavedRoute(t *testing.T) {
	world := newAffinityKeyRouteWorld(t, 2)
	world.enableAffinity("prefer", 2)

	// The ordinary Key policy picks the first turn's Key; the session then
	// keeps it even though no Key route is saved.
	first := world.request(t, "plain-window", nil)
	selected := world.selectFirst(t, first)
	require.Zero(t, RequestPolicy(first).KeyRouteEntryID, "no saved route leaves Key choice to the channel")
	common.SetContextKey(first, constant.ContextKeyChannelMultiKeyIndex, 0)
	allocation, ok := selected.ChannelAllocationByPosition(0)
	require.True(t, ok)
	common.SetContextKey(first, constant.ContextKeyChannelAllocation, allocation)
	RequestPolicy(first).BeginAttempt(selected, "default")
	bound := allocation.EntryID
	MarkRequestPolicySuccess(first, nil)
	RecordChannelAffinity(first, selected.Id)
	recorded, found := GetPreferredKeyEntryByAffinity(first)
	require.True(t, found)
	require.Equal(t, bound, recorded)

	for range 3 {
		next := world.request(t, "plain-window", nil)
		nextSelected := world.selectFirst(t, next)
		assert.Equal(t, world.channel.Id, nextSelected.Id)
		assert.Equal(t, bound, RequestPolicy(next).KeyRouteEntryID, "a plain multi-Key channel keeps the session Key")
		require.Zero(t, common.GetContextKeyInt(next, constant.ContextKeyChannelMultiKeyIndex))
	}
}

func TestChannelAffinityKeyEntryCacheCompanion(t *testing.T) {
	require.NoError(t, i18n.Init())
	setting := operation_setting.GetChannelAffinitySetting()
	previous := *setting
	t.Cleanup(func() { *setting = previous })

	for _, redisEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", redisEnabled), func(t *testing.T) {
			server := miniredis.RunT(t)
			prevRDB, prevRedis := common.RDB, common.RedisEnabled
			common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
			common.RedisEnabled = redisEnabled
			t.Cleanup(func() {
				_ = common.RDB.Close()
				common.RDB, common.RedisEnabled = prevRDB, prevRedis
			})
			cacheKey := affinityKeyRouteModel + ":default:" + t.Name()
			// Rebuild the shared handles against this subtest's Redis client so the
			// package-level singleton from an earlier test cannot leak in.
			savedCache, savedKeyEntries, savedFailures := channelAffinityCache, channelAffinityKeyEntryCache, channelAffinityFailureCache
			channelAffinityCache = cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{Namespace: cachex.Namespace(channelAffinityCacheNamespace), Redis: common.RDB, RedisCodec: cachex.IntCodec{}, RedisEnabled: func() bool { return redisEnabled }, Memory: func() *hot.HotCache[string, int] { return hot.NewHotCache[string, int](hot.LRU, 100).Build() }})
			channelAffinityKeyEntryCache = cachex.NewHybridCache[int64](cachex.HybridCacheConfig[int64]{Namespace: cachex.Namespace(channelAffinityKeyEntryCacheNamespace), Redis: common.RDB, RedisCodec: cachex.Int64Codec{}, RedisEnabled: func() bool { return redisEnabled }, Memory: func() *hot.HotCache[string, int64] { return hot.NewHotCache[string, int64](hot.LRU, 100).Build() }})
			channelAffinityFailureCache = cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{Namespace: "new-api:channel_affinity_failures:v1", Redis: common.RDB, RedisCodec: cachex.IntCodec{}, RedisEnabled: func() bool { return redisEnabled }, Memory: func() *hot.HotCache[string, int] { return hot.NewHotCache[string, int](hot.LRU, 100).Build() }})
			t.Cleanup(func() {
				channelAffinityCache, channelAffinityKeyEntryCache, channelAffinityFailureCache = savedCache, savedKeyEntries, savedFailures
			})
			// A pre-existing channel-only binding written by the previous release.
			require.NoError(t, getChannelAffinityCache().SetWithTTL(cacheKey, 11, time.Minute))
			meta := func() *gin.Context {
				return buildChannelAffinityTemplateContextForTest(channelAffinityMeta{
					CacheKey:   channelAffinityCacheNamespace + ":" + cacheKey,
					TTLSeconds: 60,
					RuleName:   "r",
				})
			}
			*setting = operation_setting.ChannelAffinitySetting{Enabled: true, SwitchOnSuccess: true, DefaultTTLSeconds: 60, FailureThreshold: 0}
			ctx := meta()
			common.SetContextKey(ctx, constant.ContextKeyChannelAllocation, model.ChannelAllocation{EntryID: 501, ChannelID: 11})
			RequestPolicy(ctx).BeginAttempt(&model.Channel{Id: 11}, "default")
			MarkRequestPolicySuccess(ctx, nil)
			RecordChannelAffinity(ctx, 11)
			bound, found, err := getChannelAffinityCache().Get(cacheKey)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, 11, bound, "the channel-only key keeps its previous value format")
			entryID, ok := GetPreferredKeyEntryByAffinity(ctx)
			require.True(t, ok)
			assert.Equal(t, int64(501), entryID)

			// FailureThreshold uses the counter keyed by the bound channel and
			// only counts misses while the channel binding still matches.
			*setting = operation_setting.ChannelAffinitySetting{Enabled: true, SwitchOnSuccess: true, DefaultTTLSeconds: 60, FailureThreshold: 1}
			failing := meta()
			RequestPolicy(failing).BeginAttempt(&model.Channel{Id: 11}, "default")
			RecordChannelFailure(failing)
			_, found, err = getChannelAffinityCache().Get(cacheKey)
			require.NoError(t, err)
			assert.False(t, found)
			_, ok = GetPreferredKeyEntryByAffinity(meta())
			assert.False(t, ok, "the failure threshold clears the companion Key binding")

			*setting = operation_setting.ChannelAffinitySetting{Enabled: true, SwitchOnSuccess: true, DefaultTTLSeconds: 60}
			reseed := meta()
			common.SetContextKey(reseed, constant.ContextKeyChannelAllocation, model.ChannelAllocation{EntryID: 601, ChannelID: 11})
			RequestPolicy(reseed).BeginAttempt(&model.Channel{Id: 11}, "default")
			MarkRequestPolicySuccess(reseed, nil)
			RecordChannelAffinity(reseed, 11)
			_, ok = GetPreferredKeyEntryByAffinity(meta())
			require.True(t, ok)
			assert.True(t, ClearCurrentChannelAffinityCache(reseed))
			_, ok = GetPreferredKeyEntryByAffinity(meta())
			assert.False(t, ok, "clearing the session cache clears the companion Key binding")
		})
	}
}
