package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type channelConcurrencyResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		Items []struct {
			Id         int    `json:"id"`
			Current    *int   `json:"current"`
			Limit      *int   `json:"limit"`
			Scope      string `json:"scope"`
			SampleTime int64  `json:"sample_time"`
			Shared     *int   `json:"shared"`
			Keys       []struct {
				Id      string `json:"id"`
				Current *int   `json:"current"`
				Limit   *int   `json:"limit"`
				Pool    string `json:"pool"`
			} `json:"keys"`
		} `json:"items"`
	} `json:"data"`
}

func TestGetChannelConcurrencySamplesVisibleChannels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupChannelCreateTest(t)
	db := model.DB
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })

	limitedSetting := fmt.Sprintf(`{"max_concurrent_requests":%d}`, 2)
	unlimitedSetting := `{"max_concurrent_requests":0}`
	channels := []*model.Channel{
		{Id: 82001, Name: "limited", Key: "k", Status: common.ChannelStatusEnabled, Models: "gpt-4o", Group: "default", Setting: &limitedSetting},
		{Id: 82002, Name: "unlimited", Key: "k", Status: common.ChannelStatusEnabled, Models: "gpt-4o", Group: "default"},
		{Id: 82003, Name: "idle", Key: "k", Status: common.ChannelStatusEnabled, Models: "gpt-4o", Group: "default", Setting: &unlimitedSetting},
	}
	require.NoError(t, db.Create(&channels).Error)
	t.Cleanup(func() { require.NoError(t, db.Delete(&channels).Error) })

	first, apiErr := service.AcquireChannelCapacity(context.Background(), 82001, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
	require.Nil(t, apiErr)
	defer first.Release()
	second, apiErr := service.AcquireChannelCapacity(context.Background(), 82001, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
	require.Nil(t, apiErr)
	defer second.Release()
	unlimited, apiErr := service.AcquireChannelCapacity(context.Background(), 82002, dto.ChannelSettings{})
	require.Nil(t, apiErr)
	defer unlimited.Release()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/concurrency?ids=82001,82002,82003,999999,82001,invalid,-1", nil)
	GetChannelConcurrency(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response channelConcurrencyResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	require.Len(t, response.Data.Items, 3, "a missing channel is omitted, an idle one is still sampled")

	items := make(map[int]struct {
		current    *int
		limit      *int
		scope      string
		sampleTime int64
	}, len(response.Data.Items))
	for _, item := range response.Data.Items {
		items[item.Id] = struct {
			current    *int
			limit      *int
			scope      string
			sampleTime int64
		}{item.Current, item.Limit, item.Scope, item.SampleTime}
	}

	limited := items[82001]
	require.NotNil(t, limited.current)
	assert.Equal(t, 2, *limited.current)
	require.NotNil(t, limited.limit)
	assert.Equal(t, 2, *limited.limit)
	assert.Equal(t, service.ChannelConcurrencyScopeInstance, limited.scope)
	assert.NotZero(t, limited.sampleTime)

	unlimitedSample := items[82002]
	require.NotNil(t, unlimitedSample.current, "an unlimited channel is counted, not reported as unknown")
	assert.Equal(t, 1, *unlimitedSample.current)
	assert.Nil(t, unlimitedSample.limit, "null limit means unlimited")

	idle := items[82003]
	require.NotNil(t, idle.current, "an idle channel is zero, not unavailable")
	assert.Equal(t, 0, *idle.current)
	assert.Nil(t, idle.limit)
}

func TestGetChannelConcurrencyReportsUnavailableSampling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupChannelCreateTest(t)
	db := model.DB
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	// A configured-but-unreachable coordinator must not turn unlimited traffic
	// away, and its missing sample must not look like zero concurrency.
	common.RedisEnabled, common.RDB = true, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })

	channel := &model.Channel{Id: 82010, Name: "unlimited", Key: "k", Status: common.ChannelStatusEnabled, Models: "gpt-4o", Group: "default"}
	require.NoError(t, db.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, db.Delete(channel).Error) })
	lease, apiErr := service.AcquireChannelCapacity(context.Background(), 82010, dto.ChannelSettings{})
	require.Nil(t, apiErr, "telemetry failure may not reject unlimited traffic")
	defer lease.Release()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/concurrency?ids=82010", nil)
	GetChannelConcurrency(c)

	var response channelConcurrencyResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	require.Len(t, response.Data.Items, 1)
	if assert.Nil(t, response.Data.Items[0].Current) {
		assert.Equal(t, service.ChannelConcurrencyScopeCluster, response.Data.Items[0].Scope)
	}
	assert.Nil(t, response.Data.Items[0].Limit)
}

func TestGetChannelConcurrencyRejectsOversizedBatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })

	ids := ""
	for id := 1; id <= maxChannelConcurrencyIds+1; id++ {
		if id > 1 {
			ids += ","
		}
		ids += fmt.Sprintf("%d", id)
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/concurrency?ids="+ids, nil)
	GetChannelConcurrency(c)

	var response channelConcurrencyResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success, "an oversized batch is an explicit error, never a silent truncation")
	assert.Contains(t, response.Message, fmt.Sprintf("maximum is %d", maxChannelConcurrencyIds))
}

func TestGetChannelConcurrencyDoesNotMutateInvalidSettings(t *testing.T) {
	setupChannelCreateTest(t)
	db := model.DB
	invalidSetting := `{"max_concurrent_requests":`
	channel := &model.Channel{Name: "invalid-concurrency-setting", Key: "k", Status: common.ChannelStatusEnabled, Models: "gpt-4o", Group: "default", Setting: &invalidSetting}
	require.NoError(t, db.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, db.Delete(channel).Error) })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/concurrency?ids=%d", channel.Id), nil)
	GetChannelConcurrency(c)

	var response channelConcurrencyResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success, "an invalid limit cannot be reported as unlimited")
	var persisted model.Channel
	require.NoError(t, db.First(&persisted, channel.Id).Error)
	require.NotNil(t, persisted.Setting)
	assert.Equal(t, invalidSetting, *persisted.Setting, "sampling must not repair or erase stored settings")
}

func concurrencyTestItem(t *testing.T, recorder *httptest.ResponseRecorder) (channelConcurrencyResponse, int) {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response channelConcurrencyResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	require.Len(t, response.Data.Items, 1)
	return response, response.Data.Items[0].Id
}

// TestGetChannelConcurrencyReportsRealKeyPools pins that one response reports
// the channel total, shared pool and every Key from one observation: the
// response is self-consistent when an admission happens between reading the
// allocations and reading the counts, a Key added after the observation is not
// zero-filled, an idle Key reads a real zero, and a configured-but-unreachable
// coordinator leaves every live value unknown while limits stay known.
func TestGetChannelConcurrencyReportsRealKeyPools(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupChannelCreateTest(t)
	db := model.DB
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })

	setting := `{"max_concurrent_requests":10}`
	channel := &model.Channel{Id: 91002, Name: "multi-key-pools", Type: 1, Key: "inherited\nzero\nindependent", Models: "gpt-4o", Group: "default",
		Status: common.ChannelStatusEnabled, Setting: &setting, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3}}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { require.NoError(t, db.Delete(channel).Error) })
	require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[1]).Update("max_concurrent_requests", 0).Error)
	require.NoError(t, db.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[2]).Update("max_concurrent_requests", 1).Error)
	snapshot, err := model.ReadChannelKeyEntriesSnapshot(t.Context(), channel.Id)
	require.NoError(t, err)
	allocations := make([]model.ChannelAllocation, 3)
	for position := range 3 {
		allocation, ok := snapshot.ChannelAllocationByPosition(position)
		require.True(t, ok)
		allocations[position] = allocation
	}
	get := func() channelConcurrencyResponse {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/concurrency?ids=%d", channel.Id), nil)
		GetChannelConcurrency(c)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var response channelConcurrencyResponse
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success, response.Message)
		require.Len(t, response.Data.Items, 1)
		return response
	}

	// An idle channel: the inherited and unlimited Keys have never held a
	// lease in this process, yet each reads a real zero.
	idle := get().Data.Items[0]
	require.NotNil(t, idle.Current)
	assert.Equal(t, 0, *idle.Current)
	require.NotNil(t, idle.Shared)
	assert.Equal(t, 0, *idle.Shared)
	require.Len(t, idle.Keys, 3)
	for _, key := range idle.Keys {
		require.NotNil(t, key.Current, "idle Key %s", key.Id)
		assert.Equal(t, 0, *key.Current, "idle Key %s", key.Id)
	}

	leases := make([]*service.ChannelCapacityLease, 0, 3)
	for _, allocation := range allocations {
		lease, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocation)
		require.Nil(t, apiErr)
		leases = append(leases, lease)
		t.Cleanup(lease.Release)
	}

	item := get().Data.Items[0]
	require.NotNil(t, item.Current)
	assert.Equal(t, 3, *item.Current)
	require.NotNil(t, item.Shared, "the shared pool is observed")
	assert.Equal(t, 1, *item.Shared)
	require.Len(t, item.Keys, 3)
	inherited, explicitZero, independent := item.Keys[0], item.Keys[1], item.Keys[2]
	assert.Equal(t, channel.KeyEntryIDStrings[0], inherited.Id)
	assert.Equal(t, "shared", inherited.Pool)
	require.NotNil(t, inherited.Limit)
	assert.Equal(t, 10, *inherited.Limit)
	require.NotNil(t, inherited.Current)
	assert.Equal(t, 1, *inherited.Current)
	assert.Equal(t, "unlimited", explicitZero.Pool)
	assert.Nil(t, explicitZero.Limit)
	require.NotNil(t, explicitZero.Current)
	assert.Equal(t, 1, *explicitZero.Current)
	assert.Equal(t, "key", independent.Pool)
	require.NotNil(t, independent.Limit)
	assert.Equal(t, 1, *independent.Limit)
	require.NotNil(t, independent.Current)
	assert.Equal(t, 1, *independent.Current)

	// Admission on the inherited pool: total, shared and the Key move together.
	second, apiErr := service.AcquireAllocationChannelCapacity(t.Context(), allocations[0])
	require.Nil(t, apiErr)
	after := get().Data.Items[0]
	require.NotNil(t, after.Current)
	assert.Equal(t, 4, *after.Current)
	require.NotNil(t, after.Shared)
	assert.Equal(t, 2, *after.Shared)
	require.Len(t, after.Keys, 3)
	require.NotNil(t, after.Keys[0].Current)
	assert.Equal(t, 2, *after.Keys[0].Current)

	// Release: total, shared and the inherited Key drop together.
	second.Release()
	released := get().Data.Items[0]
	assert.Equal(t, 3, *released.Current)
	assert.Equal(t, 1, *released.Shared)
	assert.Equal(t, 1, *released.Keys[0].Current)
	// An admission between the allocation read and the count read of one
	// request: that response keeps its single consistent instant (3/1/1), and
	// the nested request sees the admitted attempts consistently (4/2/2).
	var nested channelConcurrencyResponse
	channelConcurrencyObservedAllocationsHook = func([]int) {
		if len(nested.Data.Items) > 0 {
			return
		}
		entered, acquired := service.AcquireAllocationChannelCapacity(t.Context(), allocations[0])
		require.Nil(t, acquired)
		t.Cleanup(entered.Release)
		paused := channelConcurrencyObservedAllocationsHook
		channelConcurrencyObservedAllocationsHook = nil
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/concurrency?ids=%d", channel.Id), nil)
		GetChannelConcurrency(c)
		channelConcurrencyObservedAllocationsHook = paused
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &nested))
		entered.Release()
	}
	observed := get().Data.Items[0]
	channelConcurrencyObservedAllocationsHook = nil
	require.NotNil(t, observed.Current)
	require.NotNil(t, observed.Shared)
	require.Len(t, observed.Keys, 3)
	require.NotNil(t, observed.Keys[0].Current)
	assert.Equal(t, 3, *observed.Current, "the outer response reports the instant it counted")
	assert.Equal(t, 1, *observed.Shared)
	assert.Equal(t, 1, *observed.Keys[0].Current)
	require.Len(t, nested.Data.Items, 1)
	mid := nested.Data.Items[0]
	require.NotNil(t, mid.Current)
	require.NotNil(t, mid.Shared)
	require.Len(t, mid.Keys, 3)
	require.NotNil(t, mid.Keys[0].Current)
	assert.Equal(t, 4, *mid.Current, "the nested observation sees the admission")
	assert.Equal(t, 2, *mid.Shared, "the shared pool moves with the total")
	assert.Equal(t, 2, *mid.Keys[0].Current, "the Key moves with the shared pool")

	// A release between the allocation read and the count read of one request:
	// the hook releases the admitted lease before the count read, so the outer
	// response reports the instant it counted (3/1/1) and the nested request
	// sees the release consistently (3/1/1).
	var nestedAfterRelease channelConcurrencyResponse
	releasedLease, releaseErr := service.AcquireAllocationChannelCapacity(t.Context(), allocations[0])
	require.Nil(t, releaseErr)
	channelConcurrencyObservedAllocationsHook = func([]int) {
		if len(nestedAfterRelease.Data.Items) > 0 {
			return
		}
		releasedLease.Release()
		paused := channelConcurrencyObservedAllocationsHook
		channelConcurrencyObservedAllocationsHook = nil
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/concurrency?ids=%d", channel.Id), nil)
		GetChannelConcurrency(c)
		channelConcurrencyObservedAllocationsHook = paused
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &nestedAfterRelease))
	}
	afterRelease := get().Data.Items[0]
	channelConcurrencyObservedAllocationsHook = nil
	assert.Equal(t, 3, *afterRelease.Current)
	assert.Equal(t, 1, *afterRelease.Shared)
	assert.Equal(t, 1, *afterRelease.Keys[0].Current)
	assert.Equal(t, 1, *afterRelease.Keys[2].Current)
	require.Len(t, nestedAfterRelease.Data.Items, 1)
	settled := nestedAfterRelease.Data.Items[0]
	assert.Equal(t, 3, *settled.Current, "the nested observation sees the release")
	assert.Equal(t, 1, *settled.Shared)
	assert.Equal(t, 1, *settled.Keys[0].Current)
	assert.Equal(t, 1, *settled.Keys[2].Current)

	// A Key added after the allocation read is not zero-filled into that
	// response; the next request observes it as a real zero.
	var addedItem channelConcurrencyResponse
	channelConcurrencyObservedAllocationsHook = func([]int) {
		if len(addedItem.Data.Items) > 0 {
			return
		}
		// `key` is a reserved word on MySQL and PostgreSQL, so quote the column
		// by dialect; an unquoted INSERT fails with a syntax error there.
		keyColumn := "`key`"
		if common.MainDatabaseType() == common.DatabaseTypePostgreSQL {
			keyColumn = `"key"`
		}
		require.NoError(t, db.Exec("INSERT INTO channel_key_entries (channel_id, position, "+keyColumn+", scope_mode, upstream_protocol, models, status, config_revision, retired_at, created_time, updated_time) VALUES (?, 3, ?, 'all', 'inherit', '[]', 1, 1, 0, 0, 0)", channel.Id, "added-mid-request").Error)
		paused := channelConcurrencyObservedAllocationsHook
		channelConcurrencyObservedAllocationsHook = nil
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/concurrency?ids=%d", channel.Id), nil)
		GetChannelConcurrency(c)
		channelConcurrencyObservedAllocationsHook = paused
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &addedItem))
	}
	outer := get().Data.Items[0]
	channelConcurrencyObservedAllocationsHook = nil
	require.Len(t, outer.Keys, 3, "the outer response keeps the allocations it observed")
	require.Len(t, addedItem.Data.Items, 1)
	require.Len(t, addedItem.Data.Items[0].Keys, 4, "the next request observes the added Key")
	require.NotNil(t, addedItem.Data.Items[0].Keys[0].Current)
	assert.Equal(t, 1, *addedItem.Data.Items[0].Keys[0].Current, "the inherited Key still holds its one attempt")
	added := addedItem.Data.Items[0].Keys[3]
	require.NotNil(t, added.Current, "an added Key with no attempt reads a real zero, never unknown")
	assert.Equal(t, 0, *added.Current)
	assert.Equal(t, "shared", added.Pool)
	require.NotNil(t, added.Limit)
	assert.Equal(t, 10, *added.Limit)
	// Delete the added Key before the next request so it observes the original
	// three configured Key rows again.
	require.NoError(t, db.Where("channel_id = ? AND position = ?", channel.Id, 3).Delete(&model.ChannelKeyEntry{}).Error)
	// A configured-but-unreachable coordinator keeps the configured limits
	// known while every live value stays unknown rather than a fabricated zero.
	common.RedisEnabled, common.RDB = true, nil
	unknown := get().Data.Items[0]
	assert.Nil(t, unknown.Current)
	assert.Nil(t, unknown.Shared)
	require.Len(t, unknown.Keys, 3)
	assert.Nil(t, unknown.Keys[0].Current)
	require.NotNil(t, unknown.Keys[0].Limit)
	assert.Equal(t, 10, *unknown.Keys[0].Limit)
	assert.Nil(t, unknown.Keys[1].Current)
	assert.Nil(t, unknown.Keys[1].Limit, "an explicit-zero Key stays unlimited, not unknown")
	require.NotNil(t, unknown.Keys[2].Limit)
	assert.Equal(t, 1, *unknown.Keys[2].Limit)
	assert.Nil(t, unknown.Keys[2].Current)
}
