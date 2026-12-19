package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var channel429FixtureSequence atomic.Int32

type channel429RoutingFixture struct {
	db       *gorm.DB
	channels []*model.Channel
	settings []kitdto.ChannelSettings
}

func newChannel429RoutingFixture(t *testing.T, cached bool, threshold int) *channel429RoutingFixture {
	t.Helper()
	require.NoError(t, i18n.Init())
	db := setupChannelSelectAutoGroupsTest(t)
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousLogDB := common.IsMasterNode, model.LOG_DB
	previousRedis, previousRDB := common.RedisEnabled, common.RDB
	previousErrors, previousDisable := constant.ErrorLogEnabled, common.AutomaticDisableChannelEnabled
	affinity := operation_setting.GetChannelAffinitySetting()
	previousAffinity := *affinity
	t.Setenv("CHANNEL_BUDGET_ENABLED", "false")
	t.Setenv("LOG_SQL_DSN", "")
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.IsMasterNode = false
	require.NoError(t, model.InitLogDB())
	common.IsMasterNode = previousMaster
	common.MemoryCacheEnabled = cached
	common.RedisEnabled, common.RDB = false, nil
	constant.ErrorLogEnabled, common.AutomaticDisableChannelEnabled = false, false
	*affinity = operation_setting.ChannelAffinitySetting{RetryAvoidFailedChannels: false}
	require.NoError(t, db.AutoMigrate(&model.ModelChannelPriority{}, &model.ModelKeyRoute{}, &model.SystemTask{}))
	t.Cleanup(func() {
		common.SetMainDatabaseType(previousMain)
		common.IsMasterNode = false
		require.NoError(t, model.InitLogDB())
		model.LOG_DB = previousLogDB
		common.SetLogDatabaseType(previousLog)
		common.IsMasterNode = previousMaster
		common.RedisEnabled, common.RDB = previousRedis, previousRDB
		constant.ErrorLogEnabled, common.AutomaticDisableChannelEnabled = previousErrors, previousDisable
		*affinity = previousAffinity
	})
	fixture := &channel429RoutingFixture{db: db}
	baseID := 933000 + int(channel429FixtureSequence.Add(1))*10
	for index, priority := range []int64{100, 10, 5, 1000} {
		setting := fmt.Sprintf(`{"responses_websocket_enabled":%t,"avoid_after_429_enabled":true,"avoid_after_429_threshold":%d,"avoid_after_429_cooldown_seconds":60}`, index != 3, threshold)
		channel := &model.Channel{
			Id: baseID + index, Name: fmt.Sprintf("429-candidate-%d", index), Type: constant.ChannelTypeOpenAI,
			Key:    fmt.Sprintf("429-private-key-%d-first\n429-private-key-%d-second", baseID+index, baseID+index),
			Status: common.ChannelStatusEnabled, Group: "default", Models: "cooldown-model",
			Priority: &priority, Weight: common.GetPointer(uint(100)), Setting: &setting,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
		}
		require.NoError(t, channel.Insert())
		fixture.channels = append(fixture.channels, channel)
		fixture.settings = append(fixture.settings, channel.GetSetting())
	}
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	return fixture
}

func (fixture *channel429RoutingFixture) context() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set("id", 77)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	GetChannelConstraints(c).AddFilter(dto.ChannelFilter{Kind: dto.FilterResponsesWebSocket})
	return c
}

func (fixture *channel429RoutingFixture) record(index int, apiErr *types.NewAPIError) *gin.Context {
	c := fixture.context()
	channel := fixture.channels[index]
	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, fixture.settings[index])
	RequestPolicy(c).BeginAttempt(channel, "default")
	info := &relaycommon.RelayInfo{OriginModelName: "cooldown-model", ChannelMeta: &relaycommon.ChannelMeta{
		ChannelId: channel.Id, ChannelType: channel.Type, ChannelSetting: fixture.settings[index], UpstreamModelName: "cooldown-model",
	}}
	ProcessChannelError(c, types.ChannelError{ChannelId: channel.Id, ChannelType: channel.Type}, apiErr, info)
	return c
}

func channel429HTTPError(status int) *types.NewAPIError {
	return RelayErrorHandler(context.Background(), &http.Response{StatusCode: status,
		Body: io.NopCloser(strings.NewReader(`{"error":{"message":"provider-private-prose","code":"rate_limit_exceeded","type":"rate_limit_error"}}`))}, false)
}

func TestChannel429AvoidSkipsCoolingBeforePriorityAndRetainsEligibility(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cached), func(t *testing.T) {
			fixture := newChannel429RoutingFixture(t, cached, 1)
			fixture.record(0, channel429HTTPError(http.StatusTooManyRequests))
			for _, modelName := range []string{"cooldown-model", "cooldown-model@effort:max"} {
				c := fixture.context()
				retry := &RetryParam{Ctx: c, TokenGroup: "default", ModelName: modelName, Retry: common.GetPointer(0)}
				selected, group, selectErr := SelectChannelForRequest(c, modelName, retry)
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				assert.Equal(t, fixture.channels[1].Id, selected.Id, "cooldown beats the highest priority, not the ordinary protocol filter")
				assert.Equal(t, "default", group)
				assert.Zero(t, retry.GetRetry())
				assert.Empty(t, RequestPolicy(c).FailedChannelIDs)
				assert.True(t, slices.ContainsFunc(RequestPolicy(c).Events(), func(event PolicyEvent) bool {
					return event.ChannelID == fixture.channels[0].Id && event.Decision.Reason == "channel_429_cooldown"
				}))
				operation_setting.GetChannelAffinitySetting().RetryAvoidFailedChannels = true
				RequestPolicy(c).FailedChannelIDs = []int{fixture.channels[1].Id}
				retry.SetRetry(1)
				selected, _, err := CacheGetRandomSatisfiedChannel(retry)
				require.NoError(t, err)
				require.NotNil(t, selected)
				assert.Equal(t, fixture.channels[2].Id, selected.Id, "HTTP retry caller unions failures with cooldown")
				assert.Equal(t, 1, retry.GetRetry())
				operation_setting.GetChannelAffinitySetting().RetryAvoidFailedChannels = false
			}
		})
	}
}

func TestChannel429AvoidCountsOnlyReceivedUpstreamHTTP429Once(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  *types.NewAPIError
		want bool
	}{
		{name: "received upstream 429", err: channel429HTTPError(429), want: true},
		{name: "received 429 with policy mapping", err: channel429HTTPError(429), want: true},
		{name: "upstream 503 mapped to 429", err: channel429HTTPError(503)},
		{name: "synthetic protocol 429 over HTTP 200", err: types.WithOpenAIError(types.OpenAIError{Code: "rate_limit_exceeded"}, 429, types.ErrOptionWithUpstreamStatusCode(200))},
		{name: "envelope without a received response", err: types.WithOpenAIError(types.OpenAIError{Code: "rate_limit_exceeded"}, 429)},
		{name: "local validation", err: types.NewErrorWithStatusCode(errors.New("429"), types.ErrorCodeInvalidRequest, 429)},
		{name: "transport is not upstream source", err: types.NewErrorWithStatusCode(errors.New("network failed"), types.ErrorCodeDoRequestFailed, 429, types.ErrOptionWithUpstreamStatusCode(429))},
		{name: "capacity saturation", err: types.NewErrorWithStatusCode(errors.New("saturated"), types.ErrorCodeChannelCapacitySaturated, 429)},
		{name: "capacity code with carrier", err: types.NewErrorWithStatusCode(errors.New("saturated"), types.ErrorCodeChannelCapacitySaturated, 429, types.ErrOptionWithUpstreamStatusCode(429))},
		{name: "output committed", err: channel429HTTPError(429)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newChannel429RoutingFixture(t, true, 2)
			if tc.name == "received 429 with policy mapping" {
				ResetStatusCode(tc.err, `{"429":503}`)
			}
			if tc.name == "upstream 503 mapped to 429" {
				ResetStatusCode(tc.err, `{"503":429}`)
			}
			c := fixture.context()
			channel := fixture.channels[0]
			common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, fixture.settings[0])
			RequestPolicy(c).BeginAttempt(channel, "default")
			if tc.name == "output committed" {
				_, err := c.Writer.WriteString("answer")
				require.NoError(t, err)
			}
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channel.Id, ChannelSetting: fixture.settings[0]}}
			for range 2 {
				ProcessChannelError(c, types.ChannelError{ChannelId: channel.Id}, tc.err, info)
			}
			fresh := fixture.context()
			selected, _, selectErr := SelectChannelForRequest(fresh, "cooldown-model", &RetryParam{Ctx: fresh, TokenGroup: "default", ModelName: "cooldown-model"})
			require.Nil(t, selectErr)
			require.NotNil(t, selected)
			assert.Equal(t, channel.Id, selected.Id, "checking the same attempt twice cannot satisfy threshold two")
			fixture.record(0, tc.err)
			fresh = fixture.context()
			selected, _, selectErr = SelectChannelForRequest(fresh, "cooldown-model", &RetryParam{Ctx: fresh, TokenGroup: "default", ModelName: "cooldown-model"})
			require.Nil(t, selectErr)
			require.NotNil(t, selected)
			wantID := channel.Id
			if tc.want {
				wantID = fixture.channels[1].Id
			}
			assert.Equal(t, wantID, selected.Id)
			stored, err := model.CacheGetChannel(channel.Id)
			require.NoError(t, err)
			assert.Equal(t, common.ChannelStatusEnabled, stored.Status)
			assert.Equal(t, channel.ChannelInfo.MultiKeyStatusList, stored.ChannelInfo.MultiKeyStatusList)
		})
	}
}

func TestChannel429AvoidSharedRedisRollingWindowExpiryAndFailOpen(t *testing.T) {
	fixture := newChannel429RoutingFixture(t, true, 2)
	server := miniredis.RunT(t)
	first := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	peer := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { assert.NoError(t, first.Close()); assert.NoError(t, peer.Close()) })
	common.RedisEnabled, common.RDB = true, first
	clock := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	server.SetTime(clock)
	fixture.record(0, channel429HTTPError(429))
	common.RDB = peer
	c := fixture.context()
	selected, _, selectErr := SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	require.Equal(t, fixture.channels[0].Id, selected.Id)
	clock = clock.Add(61 * time.Second)
	server.FastForward(61 * time.Second)
	server.SetTime(clock)
	fixture.record(0, channel429HTTPError(429))
	common.RDB = first
	success := fixture.context()
	RequestPolicy(success).BeginAttempt(fixture.channels[0], "default")
	MarkRequestPolicySuccess(success, nil)
	clock = clock.Add(59 * time.Second)
	server.FastForward(59 * time.Second)
	server.SetTime(clock)
	recorded := fixture.record(0, channel429HTTPError(429))
	common.RDB = peer
	c = fixture.context()
	selected, _, selectErr = SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	assert.Equal(t, fixture.channels[1].Id, selected.Id, "independent clients share the rolling threshold; success cannot erase a newer failure")
	var recordedEvents []map[string]any
	encoded, err := common.Marshal(RequestPolicy(recorded).Events())
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(encoded, &recordedEvents))
	assert.True(t, slices.ContainsFunc(recordedEvents, func(event map[string]any) bool {
		decision, _ := event["decision"].(map[string]any)
		metadata, _ := event["channel_429_avoid"].(map[string]any)
		return decision["reason"] == "channel_429_recorded" && metadata["count"] == float64(2) && metadata["threshold"] == float64(2) && metadata["shared_store"] == "redis"
	}))
	for _, key := range server.Keys() {
		assert.Positive(t, server.TTL(key))
		assert.LessOrEqual(t, server.TTL(key), 24*time.Hour)
		assert.NotContains(t, key, "private")
	}
	clock = clock.Add(30 * time.Second)
	server.FastForward(30 * time.Second)
	server.SetTime(clock)
	fixture.record(0, channel429HTTPError(429))
	clock = clock.Add(30 * time.Second)
	server.FastForward(30 * time.Second)
	server.SetTime(clock)
	c = fixture.context()
	selected, _, selectErr = SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	assert.Equal(t, fixture.channels[0].Id, selected.Id, "a probe does not prolong active cooldown; first selection at expiry is ordinary routing")
	fixture.record(0, channel429HTTPError(429))
	fixture.record(0, channel429HTTPError(429))
	for _, backend := range []*redis.Client{nil, redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})} {
		if backend != nil {
			require.NoError(t, backend.Close())
		}
		common.RDB = backend
		fixture.record(0, channel429HTTPError(429))
		c = fixture.context()
		selected, _, selectErr = SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		assert.Equal(t, fixture.channels[0].Id, selected.Id, "Redis failure is fail-open, never no-available-channel or independent local enforcement")
	}
}

func TestChannel429AvoidConcurrentSharedCallersAndLocalFallback(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared=%t", shared), func(t *testing.T) {
			fixture := newChannel429RoutingFixture(t, true, 2)
			if shared {
				server := miniredis.RunT(t)
				client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
				t.Cleanup(func() { assert.NoError(t, client.Close()) })
				common.RedisEnabled, common.RDB = true, client
			}
			start := make(chan struct{})
			var callers sync.WaitGroup
			for range 2 {
				callers.Go(func() { <-start; fixture.record(0, channel429HTTPError(429)) })
			}
			close(start)
			callers.Wait()
			c := fixture.context()
			selected, _, selectErr := SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
			require.Nil(t, selectErr)
			require.NotNil(t, selected)
			assert.Equal(t, fixture.channels[1].Id, selected.Id, "concurrent observations cannot lose a threshold increment")
			fixture.channels[0].Setting = common.GetPointer(`{"responses_websocket_enabled":true,"avoid_after_429_enabled":false}`)
			require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", fixture.channels[0].Id).Update("setting", fixture.channels[0].Setting).Error)
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			c = fixture.context()
			selected, _, selectErr = SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
			require.Nil(t, selectErr)
			require.NotNil(t, selected)
			assert.Equal(t, fixture.channels[0].Id, selected.Id, "disabled switch ignores stale runtime state immediately")
		})
	}
}

func TestChannel429AvoidAllCoolingUsesEarliestEligibleProbe(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cached), func(t *testing.T) {
			fixture := newChannel429RoutingFixture(t, cached, 1)
			for index, duration := range []int{60, 40, 20, 1} {
				setting := fmt.Sprintf(`{"responses_websocket_enabled":%t,"avoid_after_429_enabled":true,"avoid_after_429_threshold":1,"avoid_after_429_cooldown_seconds":%d}`, index != 3, duration)
				fixture.channels[index].Setting = &setting
				fixture.settings[index] = fixture.channels[index].GetSetting()
				require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", fixture.channels[index].Id).Update("setting", setting).Error)
				fixture.record(index, channel429HTTPError(429))
			}
			require.NoError(t, model.ReloadChannelCache(t.Context()))
			c := fixture.context()
			retry := &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"}
			selected, _, selectErr := SelectChannelForRequest(c, "cooldown-model", retry)
			require.Nil(t, selectErr)
			require.NotNil(t, selected)
			assert.Equal(t, fixture.channels[2].Id, selected.Id, "expiry wins over priority, but an ineligible protocol is never a probe")
			assert.True(t, slices.ContainsFunc(RequestPolicy(c).Events(), func(event PolicyEvent) bool {
				return event.ChannelID == fixture.channels[2].Id && event.Decision.Reason == "channel_429_cooldown_probe"
			}))
			assert.Empty(t, RequestPolicy(c).SaturatedChannelIDs)
			assert.Empty(t, RequestPolicy(c).UpstreamBusyChannelIDs, "cooldown is not a capacity wait candidate")
			GetChannelConstraints(c).AddFilter(dto.ChannelFilter{Kind: dto.FilterModelIdentity, RequestedModel: "not-configured", CanonicalModel: "not-configured"})
			selected, _, selectErr = SelectChannelForRequest(c, "not-configured", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "not-configured"})
			require.NotNil(t, selectErr)
			assert.Nil(t, selected)
		})
	}
}

func TestChannel429AvoidLocalRollingWindowAndCooldownExpire(t *testing.T) {
	fixture := newChannel429RoutingFixture(t, true, 2)
	synctest.Test(t, func(t *testing.T) {
		fixture.record(0, channel429HTTPError(429))
		// This is Go's virtual clock, not a wall-clock delay or latency check.
		time.Sleep(61 * time.Second)
		fixture.record(0, channel429HTTPError(429))
		c := fixture.context()
		selected, _, selectErr := SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		assert.Equal(t, fixture.channels[0].Id, selected.Id, "an expired first observation cannot satisfy threshold two")
		fixture.record(0, channel429HTTPError(429))
		c = fixture.context()
		selected, _, selectErr = SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		assert.Equal(t, fixture.channels[1].Id, selected.Id)
		time.Sleep(60 * time.Second)
		c = fixture.context()
		selected, _, selectErr = SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
		require.Nil(t, selectErr)
		require.NotNil(t, selected)
		assert.Equal(t, fixture.channels[0].Id, selected.Id, "local fallback expires at the same exclusive cooldown boundary")
	})
}

func TestChannel429AvoidPinsAffinityAndSavedRoutesKeepTheirPrecedence(t *testing.T) {
	for _, cached := range []bool{false, true} {
		for _, mode := range []string{"ordinary", "saved route", "prefer", "strict", "token pin", "origin pin", "bound key"} {
			t.Run(fmt.Sprintf("cache=%t/%s", cached, mode), func(t *testing.T) {
				fixture := newChannel429RoutingFixture(t, cached, 1)
				first, second := fixture.channels[0], fixture.channels[1]
				fixture.record(0, channel429HTTPError(429))
				c := fixture.context()
				if mode == "saved route" {
					order, err := model.GetModelKeyRouteOrder("cooldown-model", "default")
					require.NoError(t, err)
					ids := []int64{first.KeyEntryIDs[1], first.KeyEntryIDs[0], second.KeyEntryIDs[1], second.KeyEntryIDs[0]}
					for _, channel := range fixture.channels[2:] {
						ids = append(ids, channel.KeyEntryIDs...)
					}
					_, err = model.SaveModelKeyRouteOrder("cooldown-model", "default", order.Revision, ids)
					require.NoError(t, err)
				}
				var affinityKey string
				if mode == "prefer" || mode == "strict" {
					*operation_setting.GetChannelAffinitySetting() = operation_setting.ChannelAffinitySetting{
						Enabled: true, DefaultTTLSeconds: 60, FailureThreshold: 2, SwitchOnSuccess: true,
						Rules: []operation_setting.ChannelAffinityRule{{Name: t.Name(), ModelRegex: []string{".*"}, SessionMode: mode,
							KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}}}},
					}
					c.Request.Header.Set("X-Session", t.Name())
					_, found := GetPreferredChannelByAffinity(c, "cooldown-model", "default")
					require.False(t, found)
					RecordChannelAffinity(c, first.Id)
					affinityKey, _, found = getChannelAffinityContext(c)
					require.True(t, found)
					t.Cleanup(func() { ClearCurrentChannelAffinityCache(c) })
				}
				if mode == "token pin" || mode == "origin pin" {
					pin := dto.ChannelPin{ChannelId: first.Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt}
					if mode == "origin pin" {
						pin.Source, pin.Rank, pin.RetryMode = dto.PinSourceOriginTask, dto.PinRankOriginTask, dto.PinRetrySameChannel
					}
					GetChannelConstraints(c).AddPin(pin)
				}
				if mode == "bound key" {
					require.NoError(t, fixture.db.Model(&model.ChannelKeyEntry{}).Where("id = ?", first.KeyEntryIDs[1]).Update("bound_user_id", 77).Error)
					require.NoError(t, model.ReloadChannelCache(t.Context()))
				}
				selected, _, selectErr := SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
				require.Nil(t, selectErr)
				require.NotNil(t, selected)
				hard := mode == "strict" || mode == "token pin" || mode == "origin pin" || mode == "bound key"
				want := second.Id
				if hard {
					want = first.Id
				}
				if mode == "saved route" {
					// With equal-priority saved Keys across channels, the drawn Key
					// lands on whichever healthy channel carries it.
					assert.NotEqual(t, first.Id, selected.Id, "the whole cooled channel is skipped")
					assert.Contains(t, append(slices.Clone(second.KeyEntryIDs), fixture.channels[2].KeyEntryIDs...), RequestPolicy(c).KeyRouteEntryID, "skip the whole cooled channel and pick an eligible Key on a healthy channel")
				} else {
					assert.Equal(t, want, selected.Id)
				}
				if hard {
					assert.True(t, slices.ContainsFunc(RequestPolicy(c).Events(), func(event PolicyEvent) bool {
						return event.ChannelID == first.Id && event.Decision.Reason == "channel_429_cooldown_pinned"
					}))
				}
				if affinityKey != "" {
					bound, found, err := getChannelAffinityCache().Get(affinityKey)
					require.NoError(t, err)
					assert.True(t, found)
					assert.Equal(t, first.Id, bound, "a temporary cooldown never deletes the binding")
					assert.False(t, RequestPolicy(c).AffinityReleased)
					_, failed, err := channelAffinityFailureCache.Get(affinityKey + ":" + fmt.Sprint(first.Id))
					require.NoError(t, err)
					assert.False(t, failed, "bypassing a cooling preferred channel is not an affinity failure")
				}
			})
		}
	}
}

func TestChannel429AvoidProbeTiesUseEffectiveModelPriority(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cache=%t", cached), func(t *testing.T) {
			fixture := newChannel429RoutingFixture(t, cached, 1)
			server := miniredis.RunT(t)
			server.SetTime(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
			client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			t.Cleanup(func() { assert.NoError(t, client.Close()) })
			common.RedisEnabled, common.RDB = true, client
			order, err := model.GetModelChannelPriorityOrder("cooldown-model", "default")
			require.NoError(t, err)
			_, err = model.ReorderModelChannelPriority(model.ModelChannelPriorityMove{
				Model: "cooldown-model", Group: "default", Revision: order.Revision,
				ID: fixture.channels[1].Id, TargetID: fixture.channels[0].Id, Position: "before",
			})
			require.NoError(t, err)
			for index := range fixture.channels {
				fixture.record(index, channel429HTTPError(429))
			}
			c := fixture.context()
			selected, _, selectErr := SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
			require.Nil(t, selectErr)
			require.NotNil(t, selected)
			assert.Equal(t, fixture.channels[1].Id, selected.Id, "equal server-time expiries use effective model priority, not the channel's raw priority")
			assert.True(t, slices.ContainsFunc(RequestPolicy(c).Events(), func(event PolicyEvent) bool {
				return event.ChannelID == selected.Id && event.Decision.Reason == "channel_429_cooldown_probe"
			}))
		})
	}
}

func TestChannel429AvoidAutoGroupsExhaustHealthyCandidatesBeforeProbing(t *testing.T) {
	fixture := newChannel429RoutingFixture(t, true, 1)
	for _, channel := range fixture.channels[:3] {
		fixture.record(slices.Index(fixture.channels, channel), channel429HTTPError(429))
	}
	second := fixture.channels[1]
	require.NoError(t, fixture.db.Model(second).Update("group", "vip").Error)
	require.NoError(t, fixture.db.Model(&model.Ability{}).Where("channel_id = ?", second.Id).Update("group", "vip").Error)
	// Disabling avoidance on one later-group channel makes it healthy immediately.
	require.NoError(t, fixture.db.Model(second).Update("setting", `{"responses_websocket_enabled":true,"avoid_after_429_enabled":false}`).Error)
	require.NoError(t, model.ReloadChannelCache(t.Context()))
	c := fixture.context()
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"default", "vip"})
	common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, true)
	retry := &RetryParam{Ctx: c, TokenGroup: "auto", ModelName: "cooldown-model", Retry: common.GetPointer(0)}
	selected, group, selectErr := SelectChannelForRequest(c, "cooldown-model", retry)
	require.Nil(t, selectErr)
	require.NotNil(t, selected)
	assert.Equal(t, second.Id, selected.Id)
	assert.Equal(t, "vip", group)
	assert.False(t, slices.ContainsFunc(RequestPolicy(c).Events(), func(event PolicyEvent) bool {
		return event.Decision.Reason == "channel_429_cooldown_probe"
	}), "a current-group cooldown probe cannot precede a healthy permitted later group")
	assert.Zero(t, retry.GetRetry())
}

func TestChannel429AvoidRealRedisSharesCooldownAcrossClients(t *testing.T) {
	address := os.Getenv("TEST_REDIS_ADDR")
	if address == "" {
		t.Skip("TEST_REDIS_ADDR is required for real Redis 429 cooldown verification")
	}
	first := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1, PoolSize: 1})
	peer := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1, PoolSize: 1})
	t.Cleanup(func() { assert.NoError(t, first.Close()); assert.NoError(t, peer.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	require.NoError(t, first.Ping(ctx).Err(), "configured real Redis must be reachable")
	require.NoError(t, peer.Ping(ctx).Err())
	serverInfo, err := first.Info(ctx, "server").Result()
	require.NoError(t, err)
	var version string
	for line := range strings.SplitSeq(serverInfo, "\n") {
		if value, found := strings.CutPrefix(line, "redis_version:"); found {
			version = strings.TrimSpace(value)
			break
		}
	}
	require.NotEmpty(t, version, "real Redis must report its server version")
	firstID, err := first.Do(ctx, "CLIENT", "ID").Int64()
	require.NoError(t, err)
	peerID, err := peer.Do(ctx, "CLIENT", "ID").Int64()
	require.NoError(t, err)
	require.NotEqual(t, firstID, peerID, "the two callers use independent Redis connections")
	t.Logf("redis_version=%s independent_client_ids=%d,%d", version, firstID, peerID)

	clients := []*redis.Client{first, peer}
	for _, tc := range []struct {
		cached    bool
		threshold int
	}{{false, 1}, {false, 2}, {true, 1}, {true, 2}} {
		t.Run(fmt.Sprintf("cache=%t/threshold=%d", tc.cached, tc.threshold), func(t *testing.T) {
			fixture := newChannel429RoutingFixture(t, tc.cached, tc.threshold)
			common.RedisEnabled, common.RDB = true, first
			channelID := fmt.Sprint(fixture.channels[0].Id)
			stateKey := channel429AvoidPrefix + "state:" + channelID
			t.Cleanup(func() {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				// Retire only this fixture's state and index member, never a shared DB/index.
				assert.NoError(t, peer.Del(cleanupCtx, stateKey).Err())
				assert.NoError(t, peer.ZRem(cleanupCtx, channel429AvoidIndex, channelID).Err())
			})
			require.NoError(t, peer.Del(ctx, stateKey).Err())
			require.NoError(t, peer.ZRem(ctx, channel429AvoidIndex, channelID).Err())
			var cooldownUntil int64
			// Separate request contexts alternate writers. Both clients select after
			// every observation, including an extra probe during the active cooldown.
			for observed := range tc.threshold + 2 {
				if observed > 0 {
					common.RDB = clients[(observed-1)%len(clients)]
					recorded := fixture.record(0, channel429HTTPError(http.StatusTooManyRequests))
					events := RequestPolicy(recorded).Events()
					index := slices.IndexFunc(events, func(event PolicyEvent) bool {
						return event.ChannelID == fixture.channels[0].Id && event.Decision.Reason == "channel_429_recorded"
					})
					require.GreaterOrEqual(t, index, 0, "each received upstream 429 must reach the shared store")
					metadata := events[index].Channel429Avoid
					require.NotNil(t, metadata)
					assert.Equal(t, "redis", metadata.SharedStore)
					assert.Equal(t, min(observed, tc.threshold), metadata.Count)
					assert.Equal(t, tc.threshold, metadata.Threshold)
					if observed < tc.threshold {
						assert.Zero(t, metadata.CooldownUntil)
					} else if observed == tc.threshold {
						require.Positive(t, metadata.CooldownUntil)
						cooldownUntil = metadata.CooldownUntil
						storedUntil, err := peer.ZScore(ctx, channel429AvoidIndex, channelID).Result()
						require.NoError(t, err, "the independent peer must observe the actual Redis cooldown")
						assert.Equal(t, float64(cooldownUntil), storedUntil)
					} else {
						assert.Equal(t, cooldownUntil, metadata.CooldownUntil, "an active probe never extends the shared cooldown")
					}
				}
				for _, client := range clients {
					common.RDB = client
					c := fixture.context()
					selected, group, selectErr := SelectChannelForRequest(c, "cooldown-model", &RetryParam{Ctx: c, TokenGroup: "default", ModelName: "cooldown-model"})
					require.Nil(t, selectErr)
					require.NotNil(t, selected)
					wantID := fixture.channels[0].Id
					if observed >= tc.threshold {
						wantID = fixture.channels[1].Id
						assert.True(t, slices.ContainsFunc(RequestPolicy(c).Events(), func(event PolicyEvent) bool {
							return event.ChannelID == fixture.channels[0].Id && event.Decision.Reason == "channel_429_cooldown" &&
								event.Channel429Avoid != nil && event.Channel429Avoid.SharedStore == "redis" && event.Channel429Avoid.CooldownUntil == cooldownUntil
						}))
					}
					assert.Equal(t, wantID, selected.Id, "both independent clients must route from the same threshold/cooldown state after %d observations", observed)
					assert.Equal(t, "default", group)
				}
			}
		})
	}
}

func setupChannelSelectAutoGroupsTest(t *testing.T) *gorm.DB {
	t.Helper()

	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRetryTimes := common.RetryTimes
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	originalMaxTokenAutoGroups := setting.GetMaxTokenAutoGroups()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Option{}, &model.ChannelKeyEntry{}))
	model.DB = db
	common.MemoryCacheEnabled = true
	common.RetryTimes = 0

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))

	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RetryTimes = originalRetryTimes
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMaxTokenAutoGroups)))

		if originalMemoryCacheEnabled && originalDB != nil &&
			originalDB.Migrator().HasTable(&model.Channel{}) && originalDB.Migrator().HasTable(&model.Ability{}) {
			model.InitChannelCache()
		}
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	return db
}

func createChannelSelectAutoGroupsChannel(t *testing.T, db *gorm.DB, id int, group, modelName string) {
	t.Helper()
	priority := int64(0)
	weight := uint(100)
	require.NoError(t, db.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeOpenAI,
		Key:      fmt.Sprintf("key-%d", id),
		Status:   common.ChannelStatusEnabled,
		Name:     fmt.Sprintf("channel-%d", id),
		Weight:   &weight,
		Models:   modelName,
		Group:    group,
		Priority: &priority,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestRetryAvoidsFailedChannelsAcrossPrioritiesAndGroups(t *testing.T) {
	require.NoError(t, i18n.Init())
	db := setupChannelSelectAutoGroupsTest(t)
	// Initialize dialect quoting through startup without migrating unrelated
	// tables. The ordinary service fixture otherwise uses only memory routing.
	previousMaster, previousLogDB := common.IsMasterNode, model.LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	t.Setenv("LOG_SQL_DSN", "")
	common.IsMasterNode = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	require.NoError(t, model.InitLogDB())
	common.IsMasterNode = previousMaster
	t.Cleanup(func() {
		common.IsMasterNode = false
		common.SetMainDatabaseType(previousMainType)
		require.NoError(t, model.InitLogDB())
		common.SetLogDatabaseType(previousLogType)
		model.LOG_DB = previousLogDB
		common.IsMasterNode = previousMaster
	})
	const modelName = "retry-failover"
	for _, spec := range []struct {
		id       int
		group    string
		priority int64
	}{{3101, "default", 10}, {3102, "default", 10}, {3103, "default", 5}, {3104, "vip", 10}, {3105, "default", 20}} {
		createChannelSelectAutoGroupsChannel(t, db, spec.id, spec.group, modelName)
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", spec.id).Updates(map[string]any{"priority": spec.priority, "setting": `{"responses_websocket_enabled":true}`}).Error)
		require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", spec.id).Update("priority", spec.priority).Error)
	}
	// A higher-priority channel that fails a transport filter stays excluded.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 3105).Update("setting", `{"responses_websocket_enabled":false}`).Error)
	affinity := operation_setting.GetChannelAffinitySetting()
	previousAffinity := *affinity
	t.Cleanup(func() { *affinity = previousAffinity })
	common.RetryTimes = 5
	for _, cached := range []bool{false, true} {
		for _, enabled := range []bool{false, true} {
			t.Run(fmt.Sprintf("cache=%t/enabled=%t", cached, enabled), func(t *testing.T) {
				common.MemoryCacheEnabled = cached
				model.InitChannelCache()
				affinity.RetryAvoidFailedChannels = enabled
				ctx := newRequestAutoGroupsContext()
				GetChannelConstraints(ctx).AddFilter(dto.ChannelFilter{Kind: dto.FilterResponsesWebSocket})
				state := RequestPolicy(ctx)
				state.FailedChannelIDs = []int{3101}
				retry := &RetryParam{Ctx: ctx, TokenGroup: "default", ModelName: modelName, Retry: common.GetPointer(1)}
				channel, _, err := CacheGetRandomSatisfiedChannel(retry)
				require.NoError(t, err)
				require.NotNil(t, channel)
				if !enabled {
					assert.Equal(t, 3103, channel.Id, "disabled switch preserves priority-by-attempt routing")
					return
				}
				assert.Equal(t, 3102, channel.Id, "the same-priority peer must be selected")
				state.FailedChannelIDs = append(state.FailedChannelIDs, 3102)
				retry.IncreaseRetry()
				channel, _, err = CacheGetRandomSatisfiedChannel(retry)
				require.NoError(t, err)
				require.NotNil(t, channel)
				assert.Equal(t, 3103, channel.Id)
				state.FailedChannelIDs = append(state.FailedChannelIDs, 3103)
				retry.IncreaseRetry()
				channel, _, err = CacheGetRandomSatisfiedChannel(retry)
				require.NoError(t, err)
				assert.Nil(t, channel, "failed-channel avoidance stops after every eligible channel failed")
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"default", "vip"})
				common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)
				retry.TokenGroup = "auto"
				channel, group, err := CacheGetRandomSatisfiedChannel(retry)
				require.NoError(t, err)
				require.NotNil(t, channel)
				assert.Equal(t, 3104, channel.Id, "an untried later group precedes repeating the current group")
				assert.Equal(t, "vip", group)
			})
		}
	}
	for _, retryLimit := range []int{0, 2} {
		for _, code := range []types.ErrorCode{types.ErrorCodeChannelCapacitySaturated, types.ErrorCodeChannelCapacityUnavailable} {
			t.Run(fmt.Sprintf("capacity %s preserves group and retry budget %d", code, retryLimit), func(t *testing.T) {
				common.RetryTimes = retryLimit
				common.MemoryCacheEnabled = true
				model.InitChannelCache()
				affinity.RetryAvoidFailedChannels = false
				ctx := newRequestAutoGroupsContext()
				ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"default", "vip"})
				common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)
				// An affinity attempt offset still starts at the highest priority
				// when the group's upstream retry budget is already at its boundary.
				ctx.Set(ginKeyChannelAffinityRetryOffset, retryLimit)
				GetChannelConstraints(ctx).AddFilter(dto.ChannelFilter{Kind: dto.FilterResponsesWebSocket})
				retry := &RetryParam{Ctx: ctx, TokenGroup: "auto", ModelName: modelName, Retry: common.GetPointer(retryLimit)}
				var busy []int
				for range 2 {
					channel, group, err := CacheGetRandomSatisfiedChannel(retry)
					require.NoError(t, err)
					require.NotNil(t, channel)
					assert.Equal(t, "default", group)
					busy = append(busy, channel.Id)
					require.True(t, RetryChannelAdmission(ctx, channel.Id, channelCapacityError(code), retry))
					assert.Equal(t, retryLimit, retry.GetRetry(), "capacity traversal must preserve spent retries")
					assert.False(t, retry.resetNextTry, "a rejected candidate must not reset the next upstream retry")
					assert.Equal(t, retryLimit, ctx.GetInt(ginKeyChannelAffinityRetryOffset))
				}
				assert.ElementsMatch(t, []int{3101, 3102}, busy)
				channel, group, err := CacheGetRandomSatisfiedChannel(retry)
				require.NoError(t, err)
				require.NotNil(t, channel)
				assert.Equal(t, 3103, channel.Id, "same-group free capacity precedes moving to the next group")
				assert.Equal(t, "default", group)
				assert.Zero(t, retry.GetRetry())
				require.True(t, RetryChannelAdmission(ctx, channel.Id, channelCapacityError(code), retry))
				assert.Equal(t, retryLimit, retry.GetRetry())
				channel, group, err = CacheGetRandomSatisfiedChannel(retry)
				require.NoError(t, err)
				require.NotNil(t, channel)
				assert.Equal(t, 3104, channel.Id, "next group is reached after every same-group candidate is rejected")
				assert.Equal(t, "vip", group)
			})
		}
	}
}

func TestSelectChannelForRequestRoutesBoundUserThenFallsBackOnRetry(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "bound-model"
	createChannelSelectAutoGroupsChannel(t, db, 4301, "default", modelName)

	boundUserId := 4302
	boundPriority := int64(100)
	boundWeight := uint(100)
	channelInfo := model.ChannelInfo{
		IsMultiKey:     true,
		MultiKeySize:   2,
		MultiKeyUsers:  map[int]int{0: boundUserId},
		MultiKeyModels: map[int][]string{0: {modelName}},
	}
	require.NoError(t, db.Create(&model.Channel{
		Id:          4302,
		Type:        constant.ChannelTypeOpenAI,
		Key:         "bound-key\npublic-key",
		Status:      common.ChannelStatusEnabled,
		Name:        "bound-channel",
		Models:      modelName,
		Group:       "vip",
		Priority:    &boundPriority,
		Weight:      &boundWeight,
		ChannelInfo: channelInfo,
	}).Error)
	model.InitChannelCache()

	require.NotNil(t, model.GetUserBoundChannel(boundUserId, modelName))

	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	ctx.Set("id", boundUserId)
	firstAttempt := &RetryParam{Ctx: ctx, TokenGroup: "default", ModelName: modelName, Retry: common.GetPointer(0)}
	channel, group, selectErr := SelectChannelForRequest(ctx, modelName, firstAttempt)
	require.Nil(t, selectErr)
	require.NotNil(t, channel)
	assert.Equal(t, 4302, channel.Id, "a key bound to the user outranks group routing outside the group")
	// A fixed-channel selection records the group it resolved so a saved Key
	// route can be resolved against that group; the route that served the
	// bound key is the request's own token group.
	assert.Equal(t, "default", group)
	assert.True(t, UserBoundChannelRouted(ctx))

	retryCtx := newRequestAutoGroupsContext()
	common.SetContextKey(retryCtx, constant.ContextKeyUserGroup, "default")
	retryCtx.Set("id", boundUserId)
	retryAttempt := &RetryParam{Ctx: retryCtx, TokenGroup: "default", ModelName: modelName, Retry: common.GetPointer(1)}
	channel, _, selectErr = SelectChannelForRequest(retryCtx, modelName, retryAttempt)
	require.Nil(t, selectErr)
	require.NotNil(t, channel)
	assert.Equal(t, 4301, channel.Id, "retries keep the ordinary group routing")
	assert.False(t, UserBoundChannelRouted(retryCtx))

	otherCtx := newRequestAutoGroupsContext()
	common.SetContextKey(otherCtx, constant.ContextKeyUserGroup, "default")
	otherCtx.Set("id", boundUserId+1)
	otherAttempt := &RetryParam{Ctx: otherCtx, TokenGroup: "default", ModelName: modelName, Retry: common.GetPointer(0)}
	channel, _, selectErr = SelectChannelForRequest(otherCtx, modelName, otherAttempt)
	require.Nil(t, selectErr)
	require.NotNil(t, channel)
	assert.Equal(t, 4301, channel.Id, "a bound channel is never chosen for another user")
}

func TestCacheGetRandomSatisfiedChannelUsesTokenAutoGroupsWhenGlobalAutoIsEmpty(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "auto-groups-runtime-model"
	createChannelSelectAutoGroupsChannel(t, db, 2101, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2102, "default", modelName)
	model.InitChannelCache()

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)

	retry := 0
	param := &RetryParam{
		Ctx:         ctx,
		TokenGroup:  "auto",
		ModelName:   modelName,
		RequestPath: "/v1/chat/completions",
		Retry:       &retry,
	}

	first, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 2101, first.Id)
	assert.Equal(t, "vip", selectedGroup)
	assert.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
	assert.Empty(t, setting.GetAutoGroups(), "the selection must not depend on the global Auto list")

	param.IncreaseRetry()
	second, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, 2102, second.Id)
	assert.Equal(t, "default", selectedGroup)
	assert.Equal(t, "default", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}
