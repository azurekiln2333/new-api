package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupCapacityRedis(t *testing.T) *redis.Client {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	// The deterministic in-process Redis fixture has no server run_id/uptime.
	// Real restart/cold-recovery proof belongs to TestChannelCapacityCluster.
	require.NoError(t, client.HSet(t.Context(), channelCapacityEpochKey, "run_id", "", "ready_at", 0).Err())
	t.Cleanup(func() { common.RDB, common.RedisEnabled = oldClient, oldEnabled; assert.NoError(t, client.Close()) })
	return client
}

func TestChannelCapacityR42DeadBootAndImmediatePolicy(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupCapacityRedis(t)
	for _, kind := range []string{"channel", "key", "group"} {
		t.Run(kind, func(t *testing.T) {
			database, err := gorm.Open(sqlite.Open(t.TempDir()+"/r42.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			require.NoError(t, err)
			connection, err := database.DB()
			require.NoError(t, err)
			connection.SetMaxOpenConns(1)
			oldDB, oldType := model.DB, common.MainDatabaseType()
			model.DB = database
			common.SetMainDatabaseType(common.DatabaseTypeSQLite)
			t.Cleanup(func() {
				assert.NoError(t, FlushChannelCapacityDrains(context.Background()))
				model.DB = oldDB
				common.SetMainDatabaseType(oldType)
				assert.NoError(t, connection.Close())
			})
			require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
			channel := &model.Channel{Name: kind, Type: constant.ChannelTypeOpenAI, Key: "first\nsecond", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
			channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
			require.NoError(t, channel.Insert())
			if kind == "key" {
				require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[0]).UpdateColumn("max_concurrent_requests", 1).Error)
			}
			if kind == "group" {
				raw, err := common.Marshal(map[string]any{"is_multi_key": true, "multi_key_size": 2, "key_entry_revision": channel.ChannelInfo.KeyEntryRevision,
					"concurrency_group_sequence": "1", "concurrency_groups": []map[string]any{{"id": "1", "name": "A", "max_concurrent_requests": 1}}, "key_concurrency_groups": map[string]int{channel.KeyEntryIDStrings[0]: 1, channel.KeyEntryIDStrings[1]: 1}})
				require.NoError(t, err)
				require.NoError(t, database.Model(channel).UpdateColumn("channel_info", string(raw)).Error)
			}
			require.NoError(t, database.First(channel, channel.Id).Error)
			require.NoError(t, database.Create(&model.ChannelCapacityPolicy{ChannelID: channel.Id, Generation: 9, Fingerprint: "old", PendingFingerprint: "never-drained"}).Error)
			require.NoError(t, database.Create(&model.ChannelCapacityParticipant{ChannelID: channel.Id, BootID: "dead-container", Active: true}).Error)
			allocation, ok := channel.ChannelAllocationByPosition(0)
			require.True(t, ok)
			first, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.Nil(t, apiErr, "dead SQL participants cannot block an empty Redis pool")
			t.Cleanup(first.Release)
			_, apiErr = AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.NotNil(t, apiErr)
			assert.Contains(t, apiErr.Error(), "live_count=1")
			assert.Contains(t, apiErr.Error(), "limit=1")
			if kind == "channel" {
				require.NoError(t, database.Model(channel).UpdateColumn("setting", `{"max_concurrent_requests":2}`).Error)
			}
			if kind == "key" {
				require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", allocation.EntryID).UpdateColumn("max_concurrent_requests", 2).Error)
			}
			if kind == "group" {
				var rawInfo string
				require.NoError(t, database.Model(channel).Select("channel_info").Row().Scan(&rawInfo))
				var document map[string]any
				require.NoError(t, common.UnmarshalJsonStr(rawInfo, &document))
				groups, ok := document["concurrency_groups"].([]any)
				require.True(t, ok)
				require.Len(t, groups, 1)
				group, ok := groups[0].(map[string]any)
				require.True(t, ok)
				group["max_concurrent_requests"] = 2
				raw, err := common.Marshal(document)
				require.NoError(t, err)
				require.NoError(t, database.Model(channel).UpdateColumn("channel_info", string(raw)).Error)
			}
			second, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
			require.Nil(t, apiErr, "new policy applies without waiting for an in-flight owner")
			t.Cleanup(second.Release)
			assert.NoError(t, first.Context().Err())
			assert.Equal(t, 2, *ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id].Current)
			first.Release()
			second.Release()
		})
	}
}

func TestChannelCapacityR42CoordinatorMissingAndOff(t *testing.T) {
	require.NoError(t, i18n.Init())
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = nil, false
	t.Cleanup(func() { common.RDB, common.RedisEnabled = oldClient, oldEnabled })
	settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}
	lease, apiErr := AcquireChannelCapacity(t.Context(), 71099, settings)
	if lease != nil {
		lease.Release()
	}
	require.NotNil(t, apiErr, "finite pools require the shared coordinator even when cache Redis is disabled")
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, apiErr.GetErrorCode())
	t.Setenv("CHANNEL_CAPACITY_ENFORCEMENT", "off")
	lease, apiErr = AcquireChannelCapacity(t.Context(), 71099, settings)
	require.Nil(t, apiErr)
	lease.Release()
}

func TestChannelCapacityR42SavedIdentityMismatchFailsClosed(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	oldClient := common.RDB
	common.RDB = client
	t.Cleanup(func() { common.RDB = oldClient; assert.NoError(t, client.Close()) })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/change", nil)
	common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{ChannelID: 1, EntryID: 11, Revision: 1, Key: "wrong"})
	lease, apiErr := AcquireSelectedChannelCapacity(t.Context(), c, 2, dto.ChannelSettings{})
	if lease != nil {
		lease.Release()
	}
	require.NotNil(t, apiErr, "origin-channel mismatch cannot downgrade to unlimited default admission")
	assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
}

func TestChannelCapacityR42AccountAtomicAdmission(t *testing.T) {
	require.NoError(t, i18n.Init())
	t.Setenv("CHANNEL_CAPACITY_ENFORCEMENT", "on")
	client := setupCapacityRedis(t)
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/account-capacity.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	previousDB, previousType := model.DB, common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		assert.NoError(t, connection.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.Account{}, &model.Ability{}, &model.Option{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	account := model.Account{Name: "shared", Concurrency: 1}
	require.NoError(t, db.Create(&account).Error)
	var allocations [2]model.ChannelAllocation
	for i := range allocations {
		channel := &model.Channel{Name: fmt.Sprintf("channel-%d", i), Key: "k", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
		channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
		require.NoError(t, channel.Insert())
		var ok bool
		allocations[i], ok = channel.ChannelAllocationByPosition(0)
		require.True(t, ok)
	}
	a, b := allocations[0], allocations[1]
	ctx := t.Context()
	first, apiErr := AcquireAllocationAccountCapacity(ctx, a, account.Id)
	require.Nil(t, apiErr)
	t.Cleanup(first.Release)
	for _, candidate := range []model.ChannelAllocation{b, a} {
		refused, apiErr := AcquireAllocationAccountCapacity(ctx, candidate, account.Id)
		require.Nil(t, refused)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
		assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
		var evidence ChannelCapacityEvidence
		require.NoError(t, common.Unmarshal(apiErr.Metadata, &evidence))
		want := ChannelCapacityEvidence{ResourceType: "account", ChannelID: b.ChannelID, PoolID: fmt.Sprintf("account:%d", account.Id), LiveCount: common.GetPointer(1), Limit: 1}
		if candidate.ChannelID == a.ChannelID {
			want.ResourceType, want.ChannelID, want.PoolID = "channel_pool", a.ChannelID, "0"
		}
		assert.Equal(t, want, evidence)
	}
	assert.Equal(t, common.GetPointer(0), ReadChannelConcurrency(ctx, []int{b.ChannelID})[b.ChannelID].Current)
	assert.Equal(t, common.GetPointer(1), ReadAccountConcurrency(ctx, []int{account.Id})[account.Id].Current)
	require.NoError(t, db.Model(&account).UpdateColumn("concurrency", 2).Error)
	second, apiErr := AcquireAllocationChannelCapacity(WithAccountCapacitySelection(ctx, account.Id), b)
	require.Nil(t, apiErr)
	t.Cleanup(second.Release)
	assert.Equal(t, common.GetPointer(2), ReadAccountConcurrency(ctx, []int{account.Id})[account.Id].Current)
	assert.EqualValues(t, 2, client.ZCard(ctx, channelCapacityOwnersKey).Val(), "one member per attempt, not per resource")
	require.NoError(t, client.ZRem(ctx, channelCapacityOwnersKey, first.owner).Err())
	require.False(t, first.renew())
	require.NotNil(t, first.Err())
	assert.Error(t, first.Context().Err())
	first.Release()
	assert.Equal(t, common.GetPointer(1), ReadAccountConcurrency(ctx, []int{account.Id})[account.Id].Current)
	second.Release()
	for _, id := range []int{0, account.Id + 1} {
		invalid, apiErr := AcquireAllocationAccountCapacity(WithAccountCapacitySelection(ctx, account.Id), a, id)
		require.Nil(t, invalid)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
	}
	require.NoError(t, db.Delete(&account).Error)
	missing, apiErr := AcquireAllocationAccountCapacity(ctx, a, account.Id)
	require.Nil(t, missing)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, apiErr.GetErrorCode())
	var evidence ChannelCapacityEvidence
	require.NoError(t, common.Unmarshal(apiErr.Metadata, &evidence))
	assert.Equal(t, "account_config_unavailable", evidence.ErrorClass)
	assert.Nil(t, evidence.LiveCount)
	assert.Equal(t, common.GetPointer(0), ReadAccountConcurrency(ctx, []int{account.Id})[account.Id].Current)
}

func TestChannelCapacityR42QueuedUnlimitedAttribution(t *testing.T) {
	coordinator := setupChannelWaitLocal(t)
	const channelID = 71029
	entry := channelWaitTestEntry(1, ChannelWaitCandidate{ChannelID: channelID})
	require.Nil(t, coordinator.register(entry, 10, 10))
	t.Cleanup(func() { coordinator.remove(entry) })
	dispatchChannelWaitTest(coordinator)
	require.Len(t, entry.result, 1)
	result := <-entry.result
	require.Nil(t, result.err)
	require.NotNil(t, result.grant)
	lease := result.grant.Lease
	t.Cleanup(lease.Release)
	lease.AttributeSelectedKey(channelCapacitySelectionForTest(t.Context(), channelID, 710291))
	require.True(t, lease.refreshUnlimited())
	channels, keys := ReadChannelAndKeyConcurrency(t.Context(), []int{channelID})
	assert.Equal(t, common.GetPointer(1), channels[channelID].Current, "a telemetry refresh cannot recreate the unattributed owner")
	assert.Equal(t, common.GetPointer(1), keys[710291].Current)
	assert.Equal(t, channels[channelID].SampleTime, keys[710291].SampleTime)
	lease.Release()
	assert.Equal(t, common.GetPointer(0), ReadChannelConcurrency(t.Context(), []int{channelID})[channelID].Current)
}

func TestChannelCapacityPoolsDatabaseMatrix(t *testing.T) {
	require.NoError(t, i18n.Init())
	// Full-package and focused CI commands share Redis but create fresh SQL
	// fixtures. Their durable coordinator evidence must use separate identities.
	channelNamespace := int(time.Now().UnixNano())
	for dialectIndex, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(t.TempDir() + "/capacity.db")
			case "mysql":
				if os.Getenv("TEST_MYSQL_DSN") == "" {
					t.Skip("TEST_MYSQL_DSN missing")
				}
				driver = mysql.Open(os.Getenv("TEST_MYSQL_DSN"))
			case "postgres":
				if os.Getenv("TEST_POSTGRES_DSN") == "" {
					t.Skip("TEST_POSTGRES_DSN missing")
				}
				driver = postgres.Open(os.Getenv("TEST_POSTGRES_DSN"))
			}
			database, err := gorm.Open(driver, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			require.NoError(t, err)
			connection, err := database.DB()
			require.NoError(t, err)
			connection.SetMaxOpenConns(1)
			oldDB, oldType := model.DB, common.MainDatabaseType()
			oldRedis, oldClient := common.RedisEnabled, common.RDB
			model.DB = database
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			common.RedisEnabled = false
			t.Cleanup(func() {
				require.NoError(t, FlushChannelCapacityDrains(context.Background()))
				model.DB = oldDB
				common.SetMainDatabaseType(oldType)
				common.RedisEnabled, common.RDB = oldRedis, oldClient
				require.NoError(t, connection.Close())
			})
			for range 2 {
				require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
			}
			for backendIndex, backend := range []string{"fixture", "redis"} {
				t.Run(backend, func(t *testing.T) {
					if backend == "fixture" {
						setupCapacityRedis(t)
					}
					if backend == "redis" {
						address := os.Getenv("TEST_REDIS_ADDR")
						if address == "" {
							t.Skip("TEST_REDIS_ADDR missing")
						}
						client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
						require.NoError(t, client.Ping(t.Context()).Err())
						common.RedisEnabled, common.RDB = true, client
						t.Cleanup(func() { common.RedisEnabled = false; require.NoError(t, client.Close()) })
					}
					channel := model.Channel{Id: channelNamespace + dialectIndex*10 + backendIndex, Key: "inherited\nindependent\nunlimited", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
					channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(3)})
					require.NoError(t, channel.Insert())
					channelID := channel.Id
					t.Cleanup(func() {
						for _, row := range []any{&model.ChannelCapacityParticipant{}, &model.ChannelCapacityPolicy{}, &model.ChannelKeyEntry{}, &model.Ability{}} {
							require.NoError(t, database.Where("channel_id = ?", channelID).Delete(row).Error)
						}
						require.NoError(t, database.Delete(&model.Channel{}, channelID).Error)
					})
					require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[1]).Update("max_concurrent_requests", 3).Error)
					require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[2]).Update("max_concurrent_requests", 0).Error)
					require.NoError(t, database.First(&channel, channelID).Error)
					allocations := make([]model.ChannelAllocation, 3)
					for i := range allocations {
						var ok bool
						allocations[i], ok = channel.ChannelAllocationByPosition(i)
						require.True(t, ok)
					}
					assert.Nil(t, allocations[0].MaxConcurrentRequests)
					require.NotNil(t, allocations[2].MaxConcurrentRequests)
					assert.Zero(t, *allocations[2].MaxConcurrentRequests)
					if backend == "redis" {
						client := common.RDB
						t.Cleanup(func() {
							// Registered before lease cleanup below, so actual owners
							// release before only this fixture's Redis evidence is retired.
							require.NoError(t, FlushChannelCapacityDrains(context.Background()))
							keys := []string{channelCapacityControlKey(channelID)}
							for _, entryID := range []int64{0, allocations[1].EntryID, allocations[2].EntryID} {
								keys = append(keys, channelCapacityPoolKey(channelID, entryID))
							}
							require.NoError(t, client.Del(context.Background(), keys...).Err())
						})
					}
					var leases []*ChannelCapacityLease
					t.Cleanup(func() {
						for _, lease := range leases {
							lease.Release()
						}
					})
					for _, allocation := range allocations[:2] {
						for range 3 {
							lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
							require.Nil(t, apiErr)
							leases = append(leases, lease)
						}
						_, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
						require.NotNil(t, apiErr)
						assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
					}
					assert.EqualValues(t, 6, *ReadChannelConcurrency(t.Context(), []int{channelID})[channelID].Current)
					// A configuration revision is an authorization fence, never a
					// fresh pool identity that grants three additional owners.
					require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", allocations[1].EntryID).Update("config_revision", allocations[1].Revision+1).Error)
					_, staleErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
					require.NotNil(t, staleErr)
					allocations[1].Revision++
					_, cappedErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
					require.NotNil(t, cappedErr)
					assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, cappedErr.GetErrorCode())
					for range 4 {
						lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[2])
						require.Nil(t, apiErr)
						leases = append(leases, lease)
					}
					assert.EqualValues(t, 10, *ReadChannelConcurrency(t.Context(), []int{channelID})[channelID].Current)
					coordinator := newChannelWaitCoordinator(common.RDB)
					coordinator.running = true
					first := channelWaitTestEntry(1, ChannelWaitCandidate{ChannelID: channelID, Allocation: allocations[1]})
					second := channelWaitTestEntry(2, first.candidates...)
					require.Nil(t, coordinator.register(first, 10, 10))
					require.Nil(t, coordinator.register(second, 10, 10))
					t.Cleanup(func() { coordinator.remove(first); coordinator.remove(second) })
					dispatchChannelWaitTest(coordinator)
					assert.Empty(t, first.result)
					leases[3].Release()
					dispatchChannelWaitTest(coordinator)
					select {
					case result := <-first.result:
						require.Nil(t, result.err)
						require.NotNil(t, result.grant)
						assert.Equal(t, allocations[1].EntryID, result.grant.Allocation.EntryID)
						leases = append(leases, result.grant.Lease)
					default:
						require.FailNow(t, "first independent-pool waiter did not acquire the freed slot")
					}
					assert.Empty(t, second.result, "overlapping waiters preserve FIFO")
					coordinator.remove(second)
					for _, lease := range leases {
						lease.Release()
						lease.Release()
					}
					require.NoError(t, FlushChannelCapacityDrains(t.Context()))
					// Historical active/retired SQL evidence cannot block any pool.
					state, err := model.UpdateChannelCapacityParticipant(t.Context(), channelID, "stopped-peer", true, false)
					require.NoError(t, err)
					lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[0])
					require.Nil(t, apiErr)
					leases = append(leases, lease)
					channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
					require.NoError(t, channel.Update())
					unaffected, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
					require.Nil(t, apiErr, "limit changes do not freeze an independent pool")
					leases = append(leases, unaffected)
					assert.NoError(t, lease.Context().Err())
					_, apiErr = AcquireAllocationChannelCapacity(t.Context(), allocations[0])
					require.NotNil(t, apiErr, "new default limit applies while the old owner runs")
					assert.Contains(t, apiErr.Error(), "live_count=1 limit=1")
					lease.Release()
					unaffected.Release()
					require.NoError(t, FlushChannelCapacityDrains(t.Context()))
					peerPool, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
					require.Nil(t, apiErr, "an old active boot row does not gate new Key-pool admissions")
					peerPool.Release()
					// Model an inherited pending row; v3 configuration does not create one.
					require.NoError(t, database.Model(&model.ChannelCapacityPolicy{}).Where("channel_id = ?", channelID).UpdateColumn("pending_fingerprint", "historical-pool-policy").Error)
					require.ErrorIs(t, database.Transaction(func(tx *gorm.DB) error {
						return model.RetireChannelCapacityParticipantTx(tx, channelID, "stopped-peer", state.Generation+1)
					}), model.ErrChannelKeyEntryRevisionStale)
					require.NoError(t, database.Transaction(func(tx *gorm.DB) error {
						return model.RetireChannelCapacityParticipantTx(tx, channelID, "stopped-peer", state.Generation)
					}))
					require.ErrorIs(t, database.Transaction(func(tx *gorm.DB) error {
						return model.RetireChannelCapacityParticipantTx(tx, channelID, "stopped-peer", state.Generation)
					}), model.ErrChannelKeyEntryRevisionStale)
					_, err = model.UpdateChannelCapacityParticipant(t.Context(), channelID, "stopped-peer", true, false)
					require.ErrorIs(t, err, model.ErrChannelCapacityBootRetired)
					require.NoError(t, FlushChannelCapacityDrains(t.Context()))
					replacement, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[0])
					require.Nil(t, apiErr)
					leases = append(leases, replacement)
					_, apiErr = AcquireAllocationChannelCapacity(t.Context(), allocations[0])
					require.NotNil(t, apiErr, "retiring a historical boot cannot reset the live pool cap")
					// Stale/deleted candidates in the first bounded page must not
					// permanently hide an eligible pool beyond the old 256-row cap.
					candidates := make([]ChannelWaitCandidate, channelWaitCandidateBatch+1)
					for i := range channelWaitCandidateBatch {
						allocation := allocations[1]
						allocation.EntryID = 1000000000 + int64(i)
						candidates[i] = ChannelWaitCandidate{ChannelID: channelID, Allocation: allocation}
					}
					candidates[channelWaitCandidateBatch] = ChannelWaitCandidate{ChannelID: channelID, Allocation: allocations[2]}
					tail := channelWaitTestEntry(3, candidates...)
					require.Nil(t, coordinator.register(tail, 10, 10))
					t.Cleanup(func() { coordinator.remove(tail) })
					dispatchChannelWaitTest(coordinator)
					assert.Empty(t, tail.result)
					dispatchChannelWaitTest(coordinator)
					select {
					case result := <-tail.result:
						require.Nil(t, result.err)
						require.NotNil(t, result.grant)
						assert.Equal(t, allocations[2].EntryID, result.grant.Allocation.EntryID)
						leases = append(leases, result.grant.Lease)
					default:
						require.FailNow(t, "rotation did not reach the eligible tail pool")
					}
					if backend == "redis" {
						for _, lease := range leases {
							lease.Release()
						}
						require.NoError(t, FlushChannelCapacityDrains(t.Context()))
						for _, queued := range []bool{false, true} {
							active, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
							require.Nil(t, apiErr)
							leases = append(leases, active)
							// Expired Redis ownership is the liveness boundary. The old
							// finite owner cancels and cannot renew or release a successor.
							require.NoError(t, common.RDB.ZAdd(t.Context(), active.poolKey, &redis.Z{Score: 1, Member: active.owner}).Err())
							if queued {
								entry := channelWaitTestEntry(4, ChannelWaitCandidate{ChannelID: channelID, Allocation: allocations[1]})
								require.Nil(t, coordinator.register(entry, 10, 10))
								dispatchChannelWaitTest(coordinator)
								select {
								case result := <-entry.result:
									require.Nil(t, result.err)
									require.NotNil(t, result.grant)
									leases = append(leases, result.grant.Lease)
									result.grant.Lease.Release()
								default:
									require.FailNow(t, "expired pool did not reject its queued admission")
								}
							} else {
								freed, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
								require.Nil(t, apiErr)
								leases = append(leases, freed)
								freed.Release()
							}
							require.NoError(t, FlushChannelCapacityDrains(t.Context()))
							independent, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[0])
							require.Nil(t, apiErr, "an expired private owner cannot freeze the default pool")
							leases = append(leases, independent)
							independent.Release()
							assert.False(t, active.renew(), "expired finite ownership must cancel actual provider work")
							active.Release()
							require.NoError(t, FlushChannelCapacityDrains(t.Context()))
							recovered, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
							if recovered != nil {
								leases = append(leases, recovered)
							}
							require.Nil(t, apiErr, "current unexpired owners alone decide new admission")
							recovered.Release()
							require.NoError(t, FlushChannelCapacityDrains(t.Context()))
						}
					}
				})
			}
		})
	}
}

func TestChannelCapacityPendingHotfixDatabaseMatrix(t *testing.T) {
	require.NoError(t, i18n.Init())
	t.Setenv("CHANNEL_CAPACITY_ENFORCEMENT", "on")
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(t.TempDir() + "/pending.db")
			case "mysql":
				if os.Getenv("TEST_MYSQL_DSN") == "" {
					t.Skip("TEST_MYSQL_DSN missing")
				}
				driver = mysql.Open(os.Getenv("TEST_MYSQL_DSN"))
			case "postgres":
				if os.Getenv("TEST_POSTGRES_DSN") == "" {
					t.Skip("TEST_POSTGRES_DSN missing")
				}
				driver = postgres.Open(os.Getenv("TEST_POSTGRES_DSN"))
			}
			database, err := gorm.Open(driver, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			require.NoError(t, err)
			connection, err := database.DB()
			require.NoError(t, err)
			connection.SetMaxOpenConns(1)
			oldDB, oldType := model.DB, common.MainDatabaseType()
			model.DB = database
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			t.Cleanup(func() {
				model.DB = oldDB
				common.SetMainDatabaseType(oldType)
				require.NoError(t, connection.Close())
			})
			require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
			for _, backend := range []string{"fixture", "redis"} {
				t.Run(backend, func(t *testing.T) {
					if backend == "fixture" {
						setupCapacityRedis(t)
						common.RedisEnabled = false
					} else {
						address := os.Getenv("TEST_REDIS_ADDR")
						if address == "" {
							t.Skip("TEST_REDIS_ADDR missing")
						}
						client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
						oldRedis, oldClient := common.RedisEnabled, common.RDB
						common.RedisEnabled, common.RDB = true, client
						t.Cleanup(func() {
							common.RedisEnabled, common.RDB = oldRedis, oldClient
							require.NoError(t, client.Close())
						})
						require.NoError(t, client.Ping(t.Context()).Err())
					}
					client := common.RDB
					channel := model.Channel{Id: int(time.Now().UnixNano()), Key: "pending-hotfix-key", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
					channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
					require.NoError(t, channel.Insert())
					t.Cleanup(func() {
						for _, row := range []any{&model.ChannelCapacityParticipant{}, &model.ChannelCapacityPolicy{}, &model.ChannelKeyEntry{}, &model.Ability{}} {
							require.NoError(t, database.Where("channel_id = ?", channel.Id).Delete(row).Error)
						}
						require.NoError(t, database.Delete(&model.Channel{}, channel.Id).Error)
					})
					state, err := model.UpdateChannelCapacityParticipant(t.Context(), channel.Id, "dead-boot-hotfix", true, false)
					require.NoError(t, err)
					channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
					require.NoError(t, channel.Update())
					require.NoError(t, database.First(&channel, channel.Id).Error)
					// v3 configuration no longer writes drain metadata. Seed the
					// historical pending row explicitly to model an upgraded node.
					require.NoError(t, database.Model(&model.ChannelCapacityPolicy{}).Where("channel_id = ?", channel.Id).UpdateColumn("pending_fingerprint", "historical-pending-hotfix").Error)
					allocation, ok := channel.ChannelAllocationByPosition(0)
					require.True(t, ok)
					require.NoError(t, client.HSet(t.Context(), channelCapacityControlKey(channel.Id), "generation", state.Generation, "0:generation", state.Generation, "0:count", 1).Err())
					t.Cleanup(func() {
						// The v3 owner/marker sets are global. Leases clean up their
						// exact members; only this channel's legacy hash is deleted.
						require.NoError(t, client.Del(context.Background(), channelCapacityControlKey(channel.Id)).Err())
					})
					t.Run("dead_boot_does_not_block_admission_or_diagnostic", func(t *testing.T) {
						first, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
						require.Nil(t, apiErr, "SQL pending is advisory even when the old boot never reported drained")
						require.NotNil(t, first)
						t.Cleanup(first.Release)
						// The admitted owner is visible in the shared Redis pool,
						// without adding a new SQL participant or clearing old state.
						now, err := client.Time(t.Context()).Result()
						require.NoError(t, err)
						expiry, err := client.ZScore(t.Context(), channelCapacityOwnersKey, first.owner).Result()
						require.NoError(t, err)
						assert.Greater(t, expiry, float64(now.UnixMilli()))
						var participants []model.ChannelCapacityParticipant
						require.NoError(t, database.Where("channel_id = ?", channel.Id).Find(&participants).Error)
						assert.Equal(t, []model.ChannelCapacityParticipant{{ChannelID: channel.Id, BootID: "dead-boot-hotfix", Active: true}}, participants)
						var policy model.ChannelCapacityPolicy
						require.NoError(t, database.Where("channel_id = ?", channel.Id).First(&policy).Error)
						assert.Equal(t, state.Generation, policy.Generation)
						assert.Equal(t, "historical-pending-hotfix", policy.PendingFingerprint)
						ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
						defer cancel()
						admission := NewChannelDiagnosticAdmission(ctx, 1)
						defer admission.Close()
						second, apiErr := admission.AcquireAllocation(ctx, allocation, channel.GetSetting())
						require.Nil(t, apiErr, "channel test returns a lease immediately while capacity is free")
						require.NotNil(t, second)
						t.Cleanup(second.Release)
						channels, keys := ReadChannelAndKeyConcurrency(t.Context(), []int{channel.Id})
						assert.Equal(t, common.GetPointer(2), channels[channel.Id].Current)
						assert.Equal(t, common.GetPointer(2), keys[allocation.EntryID].Current)
						assert.Equal(t, channels[channel.Id].SampleTime, keys[allocation.EntryID].SampleTime)
						require.NoError(t, database.Transaction(func(tx *gorm.DB) error {
							return model.RetireChannelCapacityParticipantTx(tx, channel.Id, "dead-boot-hotfix", state.Generation)
						}))
						require.True(t, first.renew(), "retiring the SQL boot cannot invalidate a live Redis owner")
						assert.NoError(t, second.Context().Err())
						refused, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
						require.Nil(t, refused)
						require.NotNil(t, apiErr, "real occupied leases still enforce the configured limit")
						assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
						var evidence ChannelCapacityEvidence
						require.NoError(t, common.Unmarshal(apiErr.Metadata, &evidence))
						assert.Equal(t, ChannelCapacityEvidence{ResourceType: "channel_pool", ChannelID: channel.Id, PoolID: "0", LiveCount: common.GetPointer(2), Limit: 2}, evidence)
						refused, apiErr = admission.AcquireAllocation(ctx, allocation, channel.GetSetting())
						require.Nil(t, refused)
						require.NotNil(t, apiErr, "a saturated channel test returns the same immediate local refusal")
						assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
						var diagnosticEvidence ChannelCapacityEvidence
						require.NoError(t, common.Unmarshal(apiErr.Metadata, &diagnosticEvidence))
						assert.Equal(t, evidence, diagnosticEvidence)
						first.Release()
						successor, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
						require.Nil(t, apiErr)
						require.NotNil(t, successor)
						t.Cleanup(successor.Release)
						first.Release()
						assert.Equal(t, common.GetPointer(2), ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id].Current, "an old release cannot erase its live successor")
						successor.Release()
						second.Release()
						assert.Equal(t, common.GetPointer(0), ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id].Current)
					})
					t.Run("off_counts_beyond_limit_and_bypasses_queue", func(t *testing.T) {
						t.Setenv("CHANNEL_CAPACITY_ENFORCEMENT", "off")
						stale := allocation
						stale.Revision++
						refused, apiErr := AcquireAllocationChannelCapacity(t.Context(), stale)
						require.Nil(t, refused)
						require.NotNil(t, apiErr, "the emergency switch disables capacity, not saved allocation validation")
						assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
						var leases []*ChannelCapacityLease
						t.Cleanup(func() {
							for _, lease := range leases {
								lease.Release()
							}
						})
						for range 3 {
							lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
							require.Nil(t, apiErr)
							require.NotNil(t, lease)
							leases = append(leases, lease)
						}
						ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
						defer cancel()
						waiter := NewChannelWaiter(ctx, 1)
						defer waiter.Close()
						waiter.maxTotal, waiter.maxUser = 0, 0
						grant, apiErr := waiter.Wait(ctx, []ChannelWaitCandidate{{ChannelID: channel.Id, Settings: channel.GetSetting(), Allocation: allocation}})
						require.Nil(t, apiErr, "off never registers a queue ticket or applies queue bounds")
						require.NotNil(t, grant)
						require.NotNil(t, grant.Lease)
						leases = append(leases, grant.Lease)
						assert.Empty(t, waiter.ticketID, "the bypass never created a queue ticket")
						sample := ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
						assert.Equal(t, common.GetPointer(4), sample.Current)
						common.RDB = nil
						lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
						common.RDB = client
						require.Nil(t, apiErr, "off still serves when counting Redis is unavailable")
						require.NotNil(t, lease)
						lease.Release()
						assert.NoError(t, leases[0].Context().Err())
						assert.Equal(t, common.GetPointer(4), ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id].Current)
						for _, lease := range leases {
							lease.Release()
						}
						assert.Equal(t, common.GetPointer(0), ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id].Current)
					})
				})
			}
		})
	}
}

func TestChannelCapacityLocalLifecycle(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupCapacityRedis(t)
	settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, apiErr := AcquireChannelCapacity(ctx, 71001, settings)
	require.Nil(t, apiErr)
	defer first.Release()
	// A new settings value (e.g. another key or a cache refresh) still uses
	// the channel ID's count rather than a pointer to a cached Channel.
	second, apiErr := AcquireChannelCapacity(context.Background(), 71001, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
	require.Nil(t, apiErr)
	defer second.Release()
	_, apiErr = AcquireChannelCapacity(context.Background(), 71001, settings)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
	assert.False(t, IsChannelFailure(apiErr))

	otherChannel, apiErr := AcquireChannelCapacity(context.Background(), 71002, settings)
	require.Nil(t, apiErr)
	otherChannel.Release()
	cancel()
	assert.ErrorIs(t, first.Context().Err(), context.Canceled)
	_, apiErr = AcquireChannelCapacity(context.Background(), 71001, settings)
	require.NotNil(t, apiErr, "cancellation holds the slot until upstream cleanup returns")
	first.Release()
	first.Release()
	replacement, apiErr := AcquireChannelCapacity(context.Background(), 71001, settings)
	require.Nil(t, apiErr)
	defer replacement.Release()
	first.Release()
	_, apiErr = AcquireChannelCapacity(context.Background(), 71001, settings)
	require.NotNil(t, apiErr, "repeated old release cannot free a successor's slot")

	_, apiErr = AcquireChannelCapacity(context.Background(), 71001, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
	require.NotNil(t, apiErr, "lowering a limit blocks new admissions")
	assert.NoError(t, second.Context().Err(), "a lower limit does not terminate existing attempts")
	second.Release()
	replacement.Release()
	assert.Panics(t, func() {
		lease, acquireErr := AcquireChannelCapacity(context.Background(), 71001, settings)
		require.Nil(t, acquireErr)
		defer lease.Release()
		panic("upstream handler panic")
	})
	for range 2 {
		lease, acquireErr := AcquireChannelCapacity(context.Background(), 71001, settings)
		require.Nil(t, acquireErr)
		defer lease.Release()
	}
}

func channelCapacitySelectionForTest(ctx context.Context, channelID int, entryID int64) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{ChannelID: channelID, EntryID: entryID})
	return c
}

func acquireRequestKeyCapacityForTest(t *testing.T, ctx context.Context, channelID int, entryID int64, settings dto.ChannelSettings) *ChannelCapacityLease {
	t.Helper()
	c := channelCapacitySelectionForTest(ctx, channelID, entryID)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, settings)
	lease, apiErr := AcquireRequestChannelCapacity(c, channelID)
	require.Nil(t, apiErr)
	require.NotNil(t, lease)
	t.Cleanup(lease.Release)
	return lease
}

func queuedChannelCapacityForTest(t *testing.T, coordinator *channelWaitCoordinator, channelID int) *ChannelCapacityLease {
	t.Helper()
	candidate := ChannelWaitCandidate{ChannelID: channelID, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	entry := channelWaitTestEntry(channelID, candidate)
	require.Nil(t, coordinator.register(entry, 1000, 20))
	t.Cleanup(func() { coordinator.remove(entry) })
	dispatchChannelWaitTest(coordinator)
	var result channelWaitResult
	select {
	case result = <-entry.result:
	default:
		require.FailNow(t, "queued capacity was not granted")
	}
	require.Nil(t, result.err)
	require.NotNil(t, result.grant)
	require.NotNil(t, result.grant.Lease)
	t.Cleanup(result.grant.Lease.Release)
	return result.grant.Lease
}

func exerciseSelectedChannelKeyConcurrency(t *testing.T, channelID int) {
	t.Helper()
	const entryID = int64(9007199254740993)
	for _, tc := range []struct {
		name     string
		settings dto.ChannelSettings
	}{
		{name: "limited", settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}},
		{name: "unset"},
		{name: "zero", settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionCtx, cancelSession := context.WithCancel(t.Context())
			defer cancelSession()
			messageCtx, cancelMessage := context.WithCancel(t.Context())
			cancelMessage()
			c := channelCapacitySelectionForTest(messageCtx, channelID, entryID)
			c.Request.Header.Set("Accept-Language", "en")
			lease, apiErr := AcquireSelectedChannelCapacity(sessionCtx, c, channelID, tc.settings)
			require.Nil(t, apiErr)
			require.NotNil(t, lease)
			t.Cleanup(lease.Release)
			assert.NoError(t, lease.Context().Err(), "the session, not the ended message, owns the lease")
			samples := ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			require.Len(t, samples, 1)
			require.NotNil(t, samples[entryID].Current)
			assert.Equal(t, 1, *samples[entryID].Current)
			totals := ReadChannelConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, totals[channelID].Current)
			assert.Equal(t, 1, *totals[channelID].Current)
			if tc.name == "limited" {
				_, selectedErr := AcquireSelectedChannelCapacity(sessionCtx, c, channelID, tc.settings)
				_, originalErr := AcquireChannelCapacity(sessionCtx, channelID, tc.settings)
				require.NotNil(t, selectedErr)
				require.NotNil(t, originalErr)
				assert.Equal(t, originalErr.Error(), selectedErr.Error(), "session admission retains the original translation behavior")
				assert.Equal(t, originalErr.StatusCode, selectedErr.StatusCode)
			}
			cancelSession()
			assert.ErrorIs(t, lease.Context().Err(), context.Canceled)
			samples = ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, samples[entryID].Current)
			assert.Equal(t, 1, *samples[entryID].Current, "session cancellation holds the count until socket cleanup")
			lease.Release()
			assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID}))
			totals = ReadChannelConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, totals[channelID].Current)
			assert.Zero(t, *totals[channelID].Current)
		})
	}
}

func exerciseQueuedChannelKeyConcurrency(t *testing.T, coordinator *channelWaitCoordinator, channelID int) {
	t.Helper()
	const entryA, entryB = int64(9007199254740993), int64(9007199254740994)
	for _, withProbe := range []bool{false, true} {
		t.Run(fmt.Sprintf("probe=%t", withProbe), func(t *testing.T) {
			if withProbe {
				if coordinator.client != nil {
					require.NoError(t, coordinator.client.HSet(t.Context(), channelWaitBusyKey(channelID), "until", 0).Err())
					t.Cleanup(func() {
						require.NoError(t, coordinator.client.Del(context.Background(), channelWaitBusyKey(channelID)).Err())
					})
				} else {
					coordinator.mu.Lock()
					coordinator.busy[channelID] = &channelUpstreamGate{expires: time.Now().Add(10 * time.Minute)}
					coordinator.mu.Unlock()
				}
			}
			lease := queuedChannelCapacityForTest(t, coordinator, channelID)
			for _, allocation := range []model.ChannelAllocation{
				{}, {ChannelID: channelID + 1, EntryID: entryA}, {ChannelID: channelID}, {ChannelID: channelID, EntryID: -1},
			} {
				lease.AttributeSelectedKey(channelCapacitySelectionForTest(t.Context(), allocation.ChannelID, allocation.EntryID))
			}
			assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID, channelID + 1}), "missing or stale selection cannot attribute a queue grant")
			var originalScore float64
			originalOwner, originalProbe := lease.owner, lease.waitProbeOwner
			if coordinator.client != nil {
				var err error
				originalScore, err = coordinator.client.ZScore(t.Context(), lease.key, originalOwner).Result()
				require.NoError(t, err)
				require.NoError(t, coordinator.client.PExpire(t.Context(), lease.key, 15*time.Second).Err())
			}
			c := channelCapacitySelectionForTest(t.Context(), channelID, entryA)
			lease.AttributeSelectedKey(c)
			lease.AttributeSelectedKey(c)
			lease.AttributeSelectedKey(channelCapacitySelectionForTest(t.Context(), channelID, entryB))
			samples := ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			require.Len(t, samples, 1)
			require.NotNil(t, samples[entryA].Current)
			assert.Equal(t, 1, *samples[entryA].Current, "a queued lease is attributed only once, even if selection is later replaced")
			assert.NotContains(t, samples, entryB)
			if coordinator.client != nil {
				// Attribution renames the same member in place; the admitted
				// owner already ends with its own "|entry" suffix, so keep one.
				prefix, _, _ := strings.Cut(originalOwner, "|")
				attributedOwner := fmt.Sprintf("%s|%d", prefix, entryA)
				score, err := coordinator.client.ZScore(t.Context(), lease.key, attributedOwner).Result()
				require.NoError(t, err)
				assert.Equal(t, originalScore, score, "attribution never renews the admitted slot")
				_, err = coordinator.client.ZScore(t.Context(), lease.key, originalOwner).Result()
				assert.ErrorIs(t, err, redis.Nil)
				ttl, err := coordinator.client.PTTL(t.Context(), lease.key).Result()
				require.NoError(t, err)
				assert.Positive(t, ttl, "renaming a sole member preserves key expiry")
				assert.LessOrEqual(t, ttl, 15*time.Second)
				assert.Equal(t, originalOwner, lease.owner, "admission identity stays immutable")
				assert.Equal(t, originalProbe, lease.waitProbeOwner, "probe identity is independent of Key attribution")
				require.True(t, lease.renew(), "renewal finds the attributed member without changing probe identity")
			}
			totals := ReadChannelConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, totals[channelID].Current)
			assert.Equal(t, 1, *totals[channelID].Current, "attribution and renewal leave channel totals unchanged")
			unexpected, apiErr := AcquireChannelCapacity(t.Context(), channelID, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
			if unexpected != nil {
				t.Cleanup(unexpected.Release)
			}
			require.Nil(t, unexpected)
			require.NotNil(t, apiErr)
			assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode(), "the same admitted slot still enforces the cap")
			samples = ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, samples[entryA].Current)
			assert.Equal(t, 1, *samples[entryA].Current)
			if withProbe {
				lease.MarkUpstreamAvailable()
				if coordinator.client != nil {
					remaining, err := coordinator.client.Exists(t.Context(), channelWaitBusyKey(channelID)).Result()
					require.NoError(t, err)
					assert.Zero(t, remaining, "success still clears the exact queue probe")
				} else {
					coordinator.mu.Lock()
					gate := coordinator.busy[channelID]
					coordinator.mu.Unlock()
					assert.Nil(t, gate)
				}
			}
			lease.Release()
			lease.Release()
			assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID}))
			totals = ReadChannelConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, totals[channelID].Current)
			assert.Zero(t, *totals[channelID].Current)
		})
	}
	for _, concurrent := range []bool{false, true} {
		t.Run(fmt.Sprintf("release before or during attribution/concurrent=%t", concurrent), func(t *testing.T) {
			lease := queuedChannelCapacityForTest(t, coordinator, channelID)
			c := channelCapacitySelectionForTest(t.Context(), channelID, entryA)
			if concurrent {
				start := make(chan struct{})
				var workers sync.WaitGroup
				workers.Go(func() {
					<-start
					lease.AttributeSelectedKey(c)
				})
				workers.Go(func() {
					<-start
					lease.Release()
				})
				close(start)
				workers.Wait()
			} else {
				lease.Release()
				lease.AttributeSelectedKey(c)
			}
			assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID}), "late attribution cannot outlive final cleanup")
			totals := ReadChannelConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, totals[channelID].Current)
			assert.Zero(t, *totals[channelID].Current)
		})
	}
}

func TestChannelKeyConcurrencySelectedAndQueuedLocal(t *testing.T) {
	coordinator := setupChannelWaitLocal(t)
	t.Run("selected session", func(t *testing.T) { exerciseSelectedChannelKeyConcurrency(t, 71023) })
	t.Run("queued grant", func(t *testing.T) { exerciseQueuedChannelKeyConcurrency(t, coordinator, 71024) })
}

func exerciseChannelKeyConcurrency(t *testing.T, channelID int, scope string) {
	t.Helper()
	const entryA, entryB, otherEntry = int64(9007199254740993), int64(9007199254740994), int64(9007199254740995)
	for _, tc := range []struct {
		name     string
		settings dto.ChannelSettings
	}{
		{name: "limited", settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(3)}},
		{name: "unset", settings: dto.ChannelSettings{}},
		{name: "zero", settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			first := acquireRequestKeyCapacityForTest(t, ctx, channelID, entryA, tc.settings)
			second := acquireRequestKeyCapacityForTest(t, t.Context(), channelID, entryA, tc.settings)
			third := acquireRequestKeyCapacityForTest(t, t.Context(), channelID, entryB, tc.settings)
			other := acquireRequestKeyCapacityForTest(t, t.Context(), channelID+1, otherEntry, tc.settings)
			if tc.settings.MaxConcurrentRequests != nil && *tc.settings.MaxConcurrentRequests > 0 {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				common.SetContextKey(c, constant.ContextKeyChannelSetting, tc.settings)
				common.SetContextKey(c, constant.ContextKeyChannelAllocation, model.ChannelAllocation{ChannelID: channelID, EntryID: entryB})
				rejected, apiErr := AcquireRequestChannelCapacity(c, channelID)
				if rejected != nil {
					t.Cleanup(rejected.Release)
				}
				require.Nil(t, rejected)
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
			}
			if scope == ChannelConcurrencyScopeCluster {
				if first.unlimited {
					require.True(t, first.refreshUnlimited())
				} else {
					require.True(t, first.renew())
				}
			}
			samples := ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			require.Len(t, samples, 2)
			require.NotNil(t, samples[entryA].Current)
			require.NotNil(t, samples[entryB].Current)
			assert.Equal(t, 2, *samples[entryA].Current)
			assert.Equal(t, 1, *samples[entryB].Current)
			assert.Equal(t, scope, samples[entryA].Scope)
			assert.False(t, samples[entryA].SampleTime.IsZero())
			assert.NotContains(t, samples, otherEntry, "only requested channels are sampled")
			assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), nil))
			allSamples := ReadChannelKeyConcurrency(t.Context(), []int{channelID, channelID + 1})
			require.NotNil(t, allSamples[otherEntry].Current)
			assert.Equal(t, 1, *allSamples[otherEntry].Current)
			totals := ReadChannelConcurrency(t.Context(), []int{channelID, channelID + 1})
			require.NotNil(t, totals[channelID].Current)
			require.NotNil(t, totals[channelID+1].Current)
			assert.Equal(t, 3, *totals[channelID].Current, "per-Key attribution does not change channel totals")
			assert.Equal(t, 1, *totals[channelID+1].Current)

			cancel()
			samples = ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, samples[entryA].Current)
			assert.Equal(t, 2, *samples[entryA].Current, "caller cancellation holds the owner until upstream cleanup")
			first.Release()
			first.Release()
			samples = ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, samples[entryA].Current)
			require.NotNil(t, samples[entryB].Current)
			assert.Equal(t, 1, *samples[entryA].Current, "release decrements this entry exactly once")
			assert.Equal(t, 1, *samples[entryB].Current)
			totals = ReadChannelConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, totals[channelID].Current)
			assert.Equal(t, 2, *totals[channelID].Current)
			second.Release()
			samples = ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			assert.NotContains(t, samples, entryA, "an entry without a live attempt is absent")
			third.Release()
			other.Release()
			assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID, channelID + 1}))
			totals = ReadChannelConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, totals[channelID].Current)
			assert.Zero(t, *totals[channelID].Current)

			successor := acquireRequestKeyCapacityForTest(t, t.Context(), channelID, entryA, tc.settings)
			first.Release()
			second.Release()
			third.Release()
			samples = ReadChannelKeyConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, samples[entryA].Current)
			assert.Equal(t, 1, *samples[entryA].Current, "old releases cannot drain a successor's count")
			successor.Release()
		})
	}
}

func TestChannelKeyConcurrencyLocal(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupCapacityRedis(t)
	exerciseChannelKeyConcurrency(t, 71020, ChannelConcurrencyScopeCluster)
}

func TestChannelKeyConcurrencyRejectsStaleAllocationIdentity(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupCapacityRedis(t)
	const channelID = 71022
	for _, tc := range []struct {
		name       string
		allocation model.ChannelAllocation
		dangling   bool
	}{
		{name: "missing"},
		{name: "another channel", allocation: model.ChannelAllocation{ChannelID: channelID + 1, EntryID: 710221}, dangling: true},
		{name: "zero entry", allocation: model.ChannelAllocation{ChannelID: channelID}},
		{name: "negative entry", allocation: model.ChannelAllocation{ChannelID: channelID, EntryID: -1}, dangling: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
			if tc.allocation.ChannelID > 0 {
				common.SetContextKey(c, constant.ContextKeyChannelAllocation, tc.allocation)
			}
			lease, apiErr := AcquireRequestChannelCapacity(c, channelID)
			if tc.dangling {
				// A saved selection from another channel or a negative identity is
				// an explicit local refusal, never a default-pool admission.
				require.Nil(t, lease)
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, apiErr.GetErrorCode())
				assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID, channelID + 1}), "do not guess an entry from stale selection")
				totals := ReadChannelConcurrency(t.Context(), []int{channelID})
				require.NotNil(t, totals[channelID].Current)
				assert.Zero(t, *totals[channelID].Current, "a refused attempt holds no owner")
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, lease)
			t.Cleanup(lease.Release)
			assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID, channelID + 1}), "do not guess an entry from stale selection")
			totals := ReadChannelConcurrency(t.Context(), []int{channelID})
			require.NotNil(t, totals[channelID].Current)
			assert.Equal(t, 1, *totals[channelID].Current, "unattributed owners still count for channel admission")
		})
	}
}

func TestChannelCapacityCoordinationFailureAndHealth(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRedis, previousClient, previousDisable := common.RedisEnabled, common.RDB, common.AutomaticDisableChannelEnabled
	common.RedisEnabled, common.RDB, common.AutomaticDisableChannelEnabled = true, nil, true
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB, common.AutomaticDisableChannelEnabled = previousRedis, previousClient, previousDisable
	})
	for _, unlimited := range []*int{nil, common.GetPointer(0)} {
		lease, err := AcquireChannelCapacity(context.Background(), 71003, dto.ChannelSettings{MaxConcurrentRequests: unlimited})
		require.Nil(t, err)
		lease.Release()
	}
	_, apiErr := AcquireChannelCapacity(context.Background(), 71003, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, apiErr.GetErrorCode())
	for _, code := range []types.ErrorCode{types.ErrorCodeChannelCapacitySaturated, types.ErrorCodeChannelCapacityUnavailable} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Set("channel_id", 71003)
		c.Set("auto_ban", true)
		capacityErr := channelCapacityError(code)
		assert.False(t, IsChannelFailure(capacityErr))
		assert.False(t, ShouldDisableChannel(capacityErr))
		assert.Equal(t, "stop", DecideRelayRetry(c, capacityErr, 2).Action)
		// No database/log fixture: entering the upstream error path would be
		// observable here; a local capacity rejection must return immediately.
		ProcessChannelError(c, types.ChannelError{ChannelId: 71003, AutoBan: true}, capacityErr, nil)
		assert.Empty(t, RequestPolicy(c).FailedChannelIDs)
	}
}

type capacityDiagnosticLog struct {
	sync.Mutex
	buffer bytes.Buffer
}

func (l *capacityDiagnosticLog) Write(data []byte) (int, error) {
	l.Lock()
	defer l.Unlock()
	return l.buffer.Write(data)
}

func (l *capacityDiagnosticLog) String() string {
	l.Lock()
	defer l.Unlock()
	return l.buffer.String()
}

func captureCapacityDiagnostics(t *testing.T) *capacityDiagnosticLog {
	t.Helper()
	output := &capacityDiagnosticLog{}
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = output
	common.LogWriterMu.Unlock()
	channelCapacityRedisErrorLog.Lock()
	previousFailures := channelCapacityRedisErrorLog.lastByFailure
	channelCapacityRedisErrorLog.lastByFailure = make(map[channelCapacityRedisFailure]time.Time)
	channelCapacityRedisErrorLog.Unlock()
	t.Cleanup(func() {
		channelCapacityRedisErrorLog.Lock()
		channelCapacityRedisErrorLog.lastByFailure = previousFailures
		channelCapacityRedisErrorLog.Unlock()
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
	})
	return output
}

func TestChannelCapacityCoordinationDiagnostics(t *testing.T) {
	require.NoError(t, i18n.Init())
	output := captureCapacityDiagnostics(t)
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
	const channelID = 72621
	ctx := context.WithValue(t.Context(), common.RequestIdKey, "capacity-diagnostic-request")
	settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}
	lease, apiErr := AcquireChannelCapacity(ctx, channelID, settings)
	require.Nil(t, lease)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, apiErr.GetErrorCode())

	entry := channelWaitTestEntry(72621, ChannelWaitCandidate{ChannelID: channelID, Settings: settings})
	entry.ctx = ctx
	queueErr := newChannelWaitCoordinator(nil).register(entry, 10, 2)
	require.NotNil(t, queueErr)
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, queueErr.GetErrorCode())
	busyErr := ReportChannelUpstreamBusy(ctx, channelID, 0)
	require.NotNil(t, busyErr)
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, busyErr.GetErrorCode())
	_, repeated := AcquireChannelCapacity(ctx, channelID, settings)
	require.NotNil(t, repeated)
	assert.Equal(t, apiErr.GetErrorCode(), repeated.GetErrorCode(), "suppression cannot change admission")

	logged := output.String()
	assert.Equal(t, 3, strings.Count(logged, "error_class=coordinator_missing"))
	for _, phase := range []string{"admission", "queue_register", "busy_report"} {
		assert.Equal(t, 1, strings.Count(logged, "phase="+phase+" "))
	}
	assert.Equal(t, 3, strings.Count(logged, "| capacity-diagnostic-request |"))
	assert.Equal(t, 3, strings.Count(logged, fmt.Sprintf("node=%q", common.NodeName)))
	assert.NotContains(t, logged, "new-api:channel-")

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, cancelledErr := AcquireChannelCapacity(cancelled, channelID+1, settings)
	require.NotNil(t, cancelledErr)
	assert.Equal(t, http.StatusRequestTimeout, cancelledErr.StatusCode)
	assert.Equal(t, logged, output.String(), "caller cancellation is not a coordinator failure")

	unsafeID := "forged\nredis://request-id-secret"
	unsafeCtx := context.WithValue(t.Context(), common.RequestIdKey, unsafeID)
	_, unsafeErr := AcquireChannelCapacity(unsafeCtx, channelID+2, settings)
	require.NotNil(t, unsafeErr)
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, unsafeErr.GetErrorCode())
	assert.NotContains(t, output.String(), unsafeID)
	assert.NotContains(t, output.String(), "request-id-secret")
	assert.Contains(t, output.String(), "| SYSTEM |")
}

func TestChannelCapacityDetachedSubmissionKeepsLeaseCancellation(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupCapacityRedis(t)
	clientContext, cancelClient := context.WithCancel(context.Background())
	defer cancelClient()
	settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}
	lease, apiErr := AcquireChannelCapacity(clientContext, 71006, settings)
	require.Nil(t, apiErr)
	defer lease.Release()
	detached, releaseContext := WithChannelCapacityCancellation(context.WithoutCancel(lease.Context()))
	defer releaseContext()
	cancelClient()
	assert.ErrorIs(t, lease.Context().Err(), context.Canceled)
	assert.NoError(t, detached.Err(), "native submission can finish after the client disconnects")
	assert.NoError(t, lease.control.Err(), "renewal continues until upstream cleanup")
	_, apiErr = AcquireChannelCapacity(context.Background(), 71006, settings)
	require.NotNil(t, apiErr, "detached work continues to occupy its slot")
	lease.cancel(channelCapacityError(types.ErrorCodeChannelCapacityUnavailable))
	select {
	case <-detached.Done():
	case <-time.After(time.Second):
		t.Fatal("detached upstream work did not stop after losing its capacity lease")
	}
	var cause *types.NewAPIError
	require.ErrorAs(t, context.Cause(detached), &cause)
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, cause.GetErrorCode())
	require.NotNil(t, lease.Err(), "coordination loss remains visible after client cancellation")
	lease.Release()
	// The detached continuation is a second counting handle; the successor is
	// admissible only after the last holder drains.
	releaseContext()
	successor, apiErr := AcquireChannelCapacity(context.Background(), 71006, settings)
	require.Nil(t, apiErr)
	successor.Release()
	unlimited, apiErr := AcquireChannelCapacity(context.WithoutCancel(lease.Context()), 71007, dto.ChannelSettings{})
	require.Nil(t, apiErr)
	unlimitedContext, releaseUnlimited := WithChannelCapacityCancellation(context.WithoutCancel(unlimited.Context()))
	defer releaseUnlimited()
	assert.NoError(t, unlimitedContext.Err(), "an unlimited fallback must not inherit the released previous channel's lease")
	unlimited.Release()
}

func TestChannelCapacityAdmissionRestrictions(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name  string
		setup func(*gin.Context)
		want  bool
	}{
		{name: "ordinary busy candidate", want: true},
		{name: "same channel task pin", setup: func(c *gin.Context) {
			GetChannelConstraints(c).AddPin(appdto.ChannelPin{ChannelId: 71004, Source: appdto.PinSourceOriginTask, Rank: appdto.PinRankOriginTask, RetryMode: appdto.PinRetrySameChannel})
		}},
		{name: "single attempt token pin", setup: func(c *gin.Context) {
			GetChannelConstraints(c).AddPin(appdto.ChannelPin{ChannelId: 71004, Source: appdto.PinSourceToken, Rank: appdto.PinRankToken, RetryMode: appdto.PinRetrySingleAttempt})
		}},
		{name: "strict session", setup: func(c *gin.Context) { RequestPolicy(c).SessionMode = "strict" }},
		{name: "response started", setup: func(c *gin.Context) { c.Writer.WriteHeaderNow() }},
		{name: "client cancelled", setup: func(c *gin.Context) {
			ctx, cancel := context.WithCancel(c.Request.Context())
			cancel()
			c.Request = c.Request.WithContext(ctx)
		}},
	} {
		for _, code := range []types.ErrorCode{
			types.ErrorCodeChannelCapacitySaturated,
			types.ErrorCodeChannelCapacityUnavailable,
			types.ErrorCodeChannelCapacityQueueFull,
			types.ErrorCodeChannelCapacityWaitTimeout,
		} {
			t.Run(tc.name+"/"+string(code), func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				if tc.setup != nil {
					tc.setup(c)
				}
				retry := &RetryParam{Ctx: c, Retry: common.GetPointer(2)}
				assert.Equal(t, tc.want, RetryChannelAdmission(c, 71004, channelCapacityError(code), retry))
				assert.False(t, RetryChannelAdmission(c, 71004, channelCapacityError(code), retry), "a candidate is not traversed twice")
				assert.Equal(t, 2, retry.GetRetry(), "local admission leaves the upstream retry budget untouched")
				assert.Empty(t, RequestPolicy(c).FailedChannelIDs)
				if tc.want {
					assert.Contains(t, RequestPolicy(c).ChannelSelectionExclusions(), 71004)
				} else {
					assert.Empty(t, RequestPolicy(c).CapacityRejectedChannelIDs)
				}
			})
		}
	}
}

func TestChannelCapacityUnlimitedCountsInLocalMode(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupCapacityRedis(t)
	channelID := 71010
	for _, unlimited := range []*int{nil, common.GetPointer(0)} {
		settings := dto.ChannelSettings{MaxConcurrentRequests: unlimited}
		first, apiErr := AcquireChannelCapacity(context.Background(), channelID, settings)
		require.Nil(t, apiErr)
		second, apiErr := AcquireChannelCapacity(context.Background(), channelID, settings)
		require.Nil(t, apiErr, "zero or unset never rejects")
		samples := ReadChannelConcurrency(context.Background(), []int{channelID, channelID + 1})
		require.NotNil(t, samples[channelID].Current)
		assert.Equal(t, 2, *samples[channelID].Current, "unlimited attempts are counted, not dropped")
		assert.Equal(t, ChannelConcurrencyScopeCluster, samples[channelID].Scope)
		assert.False(t, samples[channelID].SampleTime.IsZero())
		require.NotNil(t, samples[channelID+1].Current)
		assert.Equal(t, 0, *samples[channelID+1].Current, "an idle channel is zero, never unavailable")
		first.Release()
		first.Release()
		samples = ReadChannelConcurrency(context.Background(), []int{channelID})
		require.NotNil(t, samples[channelID].Current)
		assert.Equal(t, 1, *samples[channelID].Current, "release is idempotent")
		second.Release()
		samples = ReadChannelConcurrency(context.Background(), []int{channelID})
		require.NotNil(t, samples[channelID].Current)
		assert.Equal(t, 0, *samples[channelID].Current)
	}
}

func TestChannelCapacityUnlimitedTelemetryLossNeverRejects(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
	channelID := 71011
	lease := acquireRequestKeyCapacityForTest(t, t.Context(), channelID, 710111, dto.ChannelSettings{})
	samples := ReadChannelConcurrency(t.Context(), []int{channelID})
	assert.Nil(t, samples[channelID].Current, "without shared Redis there is no fabricated local zero")
	assert.Equal(t, ChannelConcurrencyScopeCluster, samples[channelID].Scope)
	lease.Release()
	assert.Nil(t, ReadChannelConcurrency(t.Context(), []int{channelID})[channelID].Current)
}

func TestChannelCapacityUnlimitedDetachedContinuationKeepsCounting(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupCapacityRedis(t)
	channelID := 71012
	const entryID = int64(710121)
	lease := acquireRequestKeyCapacityForTest(t, t.Context(), channelID, entryID, dto.ChannelSettings{})
	// A detached native submission continues after the client leaves.
	detached, releaseDetached := WithChannelCapacityCancellation(context.WithoutCancel(lease.Context()))
	t.Cleanup(releaseDetached)
	assert.NoError(t, detached.Err(), "an unlimited attempt has no coordination loss to propagate")
	lease.Release()
	lease.Release()
	samples := ReadChannelConcurrency(context.Background(), []int{channelID})
	require.NotNil(t, samples[channelID].Current)
	assert.Equal(t, 1, *samples[channelID].Current, "a repeated base release cannot drain work a detached continuation still holds")
	keySamples := ReadChannelKeyConcurrency(t.Context(), []int{channelID})
	require.NotNil(t, keySamples[entryID].Current)
	assert.Equal(t, 1, *keySamples[entryID].Current, "detached holders retain one Key owner, not one count per holder")
	releaseDetached()
	releaseDetached()
	assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID}))
	samples = ReadChannelConcurrency(context.Background(), []int{channelID})
	require.NotNil(t, samples[channelID].Current)
	assert.Equal(t, 0, *samples[channelID].Current, "the last holder drains the count exactly once")

	// A stale detached context from a drained attempt must not resurrect it.
	released, apiErr := AcquireChannelCapacity(context.Background(), channelID, dto.ChannelSettings{})
	require.Nil(t, apiErr)
	released.Release()
	_, releaseStale := WithChannelCapacityCancellation(context.WithoutCancel(released.Context()))
	releaseStale()
	samples = ReadChannelConcurrency(context.Background(), []int{channelID})
	require.NotNil(t, samples[channelID].Current)
	assert.Equal(t, 0, *samples[channelID].Current)

	// A limited attempt inheriting a drained unlimited context must not retain
	// that old owner nor fail its own lifecycle.
	limitedChannel := channelID + 1
	limited, apiErr := AcquireChannelCapacity(context.WithoutCancel(lease.Context()), limitedChannel, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
	require.Nil(t, apiErr)
	limitedContext, releaseLimited := WithChannelCapacityCancellation(context.WithoutCancel(limited.Context()))
	assert.NoError(t, limitedContext.Err())
	releaseLimited()
	limited.Release()
	samples = ReadChannelConcurrency(context.Background(), []int{limitedChannel})
	require.NotNil(t, samples[limitedChannel].Current)
	assert.Equal(t, 0, *samples[limitedChannel].Current)
}

// capacityRedisFaultHook injects a lost command or lost reply without timing
// sleeps. Real Redis still owns every successful slot and renewal.
type capacityRedisFaultHook struct {
	before                atomic.Bool
	after                 atomic.Bool
	failPipelineOnce      atomic.Bool
	afterPipelineOnce     atomic.Bool
	beforeZRem            atomic.Bool
	afterZRem             atomic.Bool
	holdAfterZRem         atomic.Bool
	holdRetryAfterFailure atomic.Bool
	holdZRem              atomic.Bool
	failure               error
	afterPipeline         func()
	zremBlocked           chan struct{}
	allowZRem             <-chan struct{}
}

// ownerZRem restricts fault injection to the canonical owner set. Release also
// removes the telemetry marker and queue keys through the same client; letting
// those consume the hold gate blocks the caller before it can open the gate.
func (h *capacityRedisFaultHook) ownerZRem(cmd redis.Cmder) bool {
	args := cmd.Args()
	return len(args) > 1 && fmt.Sprint(args[1]) == channelCapacityOwnersKey
}

func (h *capacityRedisFaultHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	if cmd.Name() == "zrem" {
		owner := h.ownerZRem(cmd)
		if owner && h.beforeZRem.CompareAndSwap(true, false) {
			if h.holdRetryAfterFailure.Load() {
				h.holdZRem.Store(true)
			}
			if h.failure != nil {
				return ctx, h.failure
			}
			return ctx, context.DeadlineExceeded
		}
		if owner && h.holdZRem.CompareAndSwap(true, false) {
			if h.zremBlocked != nil {
				close(h.zremBlocked)
			}
			<-h.allowZRem
		}
	}
	if h.before.Load() && (cmd.Name() == "eval" || cmd.Name() == "evalsha") {
		if h.failure != nil {
			return ctx, h.failure
		}
		return ctx, context.DeadlineExceeded
	}
	return ctx, nil
}

func (h *capacityRedisFaultHook) AfterProcess(_ context.Context, cmd redis.Cmder) error {
	if cmd.Name() == "zrem" {
		if h.ownerZRem(cmd) && h.afterZRem.CompareAndSwap(true, false) {
			if h.holdAfterZRem.Load() {
				h.holdZRem.Store(true)
			}
			return context.DeadlineExceeded
		}
	}
	if h.after.Load() && (cmd.Name() == "eval" || cmd.Name() == "evalsha") {
		return context.DeadlineExceeded
	}
	return nil
}

func (h *capacityRedisFaultHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	if h.failPipelineOnce.CompareAndSwap(true, false) {
		if h.failure != nil {
			return ctx, h.failure
		}
		return ctx, context.DeadlineExceeded
	}
	if h.before.Load() {
		if h.failure != nil {
			return ctx, h.failure
		}
		return ctx, context.DeadlineExceeded
	}
	return ctx, nil
}

func (h *capacityRedisFaultHook) AfterProcessPipeline(context.Context, []redis.Cmder) error {
	failed := h.after.Swap(false)
	callback := h.afterPipelineOnce.Swap(false)
	if (failed || callback) && h.afterPipeline != nil {
		h.afterPipeline()
	}
	if failed {
		return context.DeadlineExceeded
	}
	return nil
}

// Lose one successful integer reply at the actual socket boundary. Returning
// EOF makes go-redis replay the command internally, unlike an AfterProcess hook.
// Other replies, including PING and NOSCRIPT, pass through unchanged.
type capacityLostReplyConn struct {
	net.Conn
	reader    *bufio.Reader
	loseReply *atomic.Bool
	replyHead string
}

func (c *capacityLostReplyConn) Read(data []byte) (int, error) {
	if c.loseReply.Load() {
		replyHead := c.replyHead
		if replyHead == "" {
			replyHead = ":1\r\n"
		}
		header, err := c.reader.Peek(len(replyHead))
		if err == nil && bytes.Equal(header, []byte(replyHead)) && c.loseReply.CompareAndSwap(true, false) {
			_ = c.Conn.Close()
			return 0, io.EOF
		}
	}
	return c.reader.Read(data)
}

func waitForChannelCapacityReleaseCleanup(t *testing.T, lease *ChannelCapacityLease) {
	t.Helper()
	require.NotNil(t, lease.releaseCleanupDone, "failed release schedules owner-specific cleanup")
	select {
	case <-lease.releaseCleanupDone:
	case <-time.After(3 * time.Second):
		t.Fatal("owner-specific cleanup did not finish publication and bookkeeping")
	}
}

// channelCapacityAdmissionForTest uses the same full resource vector as the host
// while allowing exact-owner replay and deterministic renewal fault injection.
func channelCapacityAdmissionForTest(ctx context.Context, client *redis.Client, channelID, limit int, owner string, ttl time.Duration) *redis.Cmd {
	keys := []string{channelCapacityOwnersKey, channelCapacityEpochKey, channelPoolQueueKey(channelID, 0), channelWaitGlobalKey, channelAccountQueueKey(0), "new-api:capacity:{leases}:admission:" + owner}
	return channelCapacityAcquireScript.Run(ctx, client, keys, limit, owner, ttl.Milliseconds(), 0, 1)
}

func channelWaitReceiptForTest(t *testing.T, owner string) string {
	t.Helper()
	parts := strings.SplitN(owner, ":", 4)
	require.Len(t, parts, 4)
	nonce, _, ok := strings.Cut(parts[3], "|")
	require.True(t, ok)
	return channelWaitGrantKey(nonce)
}

func cleanupChannelCapacityForTest(t *testing.T, client *redis.Client, channelID int) {
	t.Helper()
	prefix := fmt.Sprintf("%d:", channelID)
	for _, key := range []string{channelCapacityOwnersKey, channelCapacityIncompleteKey} {
		members, err := client.ZRange(context.Background(), key, 0, -1).Result()
		require.NoError(t, err)
		for _, member := range members {
			if strings.HasPrefix(member, prefix) {
				require.NoError(t, client.ZRem(context.Background(), key, member).Err())
			}
		}
	}
}

func TestChannelCapacityRedis(t *testing.T) {
	address := os.Getenv("TEST_REDIS_ADDR")
	if address == "" {
		t.Skip("TEST_REDIS_ADDR is required for real Redis capacity verification")
	}
	require.NoError(t, i18n.Init())
	client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
	peer := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	ctx := context.Background()
	require.NoError(t, client.Ping(ctx).Err(), "configured Redis fixture must be available")
	serverInfo, err := client.Info(ctx, "server").Result()
	require.NoError(t, err)
	for line := range strings.SplitSeq(serverInfo, "\n") {
		if strings.HasPrefix(line, "redis_version:") {
			t.Log(strings.TrimSpace(line))
		}
	}
	channelID := int(time.Now().UnixNano())
	t.Run("per-Key owners retain channel totals", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		exerciseChannelKeyConcurrency(t, channelID+20, ChannelConcurrencyScopeCluster)
	})
	t.Run("selected sessions and queued grants retain Key attribution", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		t.Run("selected session", func(t *testing.T) { exerciseSelectedChannelKeyConcurrency(t, channelID+22) })
		coordinator := newChannelWaitCoordinator(client)
		coordinator.running = true
		t.Run("queued grant", func(t *testing.T) { exerciseQueuedChannelKeyConcurrency(t, coordinator, channelID+23) })
	})
	t.Run("queued attribution failures preserve the slot and probe", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, peer
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		const entryID = int64(9007199254740993)
		for _, lostReply := range []bool{false, true} {
			t.Run(fmt.Sprintf("lost reply=%t", lostReply), func(t *testing.T) {
				isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
				t.Cleanup(func() { _ = isolated.Close() })
				fault := &capacityRedisFaultHook{}
				isolated.AddHook(fault)
				coordinator := newChannelWaitCoordinator(isolated)
				coordinator.running = true
				queuedChannel := channelID + 24
				busyKey := channelWaitBusyKey(queuedChannel)
				require.NoError(t, peer.HSet(ctx, busyKey, "until", 0).Err())
				t.Cleanup(func() { require.NoError(t, peer.Del(ctx, busyKey).Err()) })
				lease := queuedChannelCapacityForTest(t, coordinator, queuedChannel)
				require.NoError(t, channelCapacityAttributeKeyScript.Load(ctx, isolated).Err())
				if lostReply {
					fault.after.Store(true)
				} else {
					fault.before.Store(true)
				}
				lease.AttributeSelectedKey(channelCapacitySelectionForTest(t.Context(), queuedChannel, entryID))
				fault.before.Store(false)
				fault.after.Store(false)
				lease.AttributeSelectedKey(channelCapacitySelectionForTest(t.Context(), queuedChannel, entryID))
				assert.NoError(t, lease.Context().Err(), "telemetry failure never cancels admitted traffic")
				assert.Nil(t, lease.Err())
				samples := ReadChannelKeyConcurrency(t.Context(), []int{queuedChannel})
				if lostReply {
					require.NotNil(t, samples[entryID].Current, "Redis committed the attribution before its reply was lost")
					assert.Equal(t, 1, *samples[entryID].Current)
				} else {
					assert.Empty(t, samples, "a failed write keeps the admitted owner unattributed")
				}
				require.True(t, lease.renew(), "either possible member name retains the same lease")
				probe, err := peer.HGet(ctx, busyKey, "probe").Result()
				require.NoError(t, err)
				assert.Equal(t, lease.waitProbeOwner, probe)
				totals := ReadChannelConcurrency(t.Context(), []int{queuedChannel})
				require.NotNil(t, totals[queuedChannel].Current)
				assert.Equal(t, 1, *totals[queuedChannel].Current)
				if lostReply {
					fault.beforeZRem.Store(true)
				}
				lease.Release()
				if lostReply {
					waitForChannelCapacityReleaseCleanup(t, lease)
				}
				assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{queuedChannel}))
				totals = ReadChannelConcurrency(t.Context(), []int{queuedChannel})
				require.NotNil(t, totals[queuedChannel].Current)
				assert.Zero(t, *totals[queuedChannel].Current, "immediate or retried cleanup removes the attributed alias")
				probe, err = peer.HGet(ctx, busyKey, "probe").Result()
				assert.ErrorIs(t, err, redis.Nil)
				assert.Empty(t, probe, "release still clears its original probe identity")
			})
		}
	})
	t.Run("queued attribution serializes with renewal", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, peer
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		coordinator := newChannelWaitCoordinator(client)
		coordinator.running = true
		queuedChannel := channelID + 25
		lease := queuedChannelCapacityForTest(t, coordinator, queuedChannel)
		const entryID = int64(9007199254740993)
		c := channelCapacitySelectionForTest(t.Context(), queuedChannel, entryID)
		start := make(chan struct{})
		renewed := make(chan bool, 1)
		var workers sync.WaitGroup
		workers.Go(func() {
			<-start
			lease.AttributeSelectedKey(c)
		})
		workers.Go(func() {
			<-start
			renewed <- lease.renew()
		})
		close(start)
		workers.Wait()
		require.True(t, <-renewed)
		assert.NoError(t, lease.Context().Err())
		samples := ReadChannelKeyConcurrency(t.Context(), []int{queuedChannel})
		require.Len(t, samples, 1)
		require.NotNil(t, samples[entryID].Current)
		assert.Equal(t, 1, *samples[entryID].Current)
		totals := ReadChannelConcurrency(t.Context(), []int{queuedChannel})
		require.NotNil(t, totals[queuedChannel].Current)
		assert.Equal(t, 1, *totals[queuedChannel].Current)
	})
	t.Run("expired queued attribution cannot revive or release a successor", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, peer
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		coordinator := newChannelWaitCoordinator(client)
		coordinator.running = true
		queuedChannel := channelID + 26
		lease := queuedChannelCapacityForTest(t, coordinator, queuedChannel)
		require.NoError(t, peer.ZAdd(ctx, lease.key, &redis.Z{Score: 0, Member: lease.owner}).Err())
		lease.AttributeSelectedKey(channelCapacitySelectionForTest(t.Context(), queuedChannel, 710261))
		assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{queuedChannel}))
		successor, apiErr := acquireRedisChannelCapacity(t.Context(), peer, queuedChannel, 1)
		require.Nil(t, apiErr)
		require.NotNil(t, successor)
		t.Cleanup(successor.Release)
		assert.False(t, lease.renew(), "expired ownership remains fail-closed")
		lease.Release()
		totals := ReadChannelConcurrency(t.Context(), []int{queuedChannel})
		require.NotNil(t, totals[queuedChannel].Current)
		assert.Equal(t, 1, *totals[queuedChannel].Current, "stale alias cleanup cannot release another owner")
		assert.NoError(t, successor.Context().Err())
	})
	t.Run("independent clients and owner release", func(t *testing.T) {
		first, apiErr := acquireRedisChannelCapacity(ctx, client, channelID, 2)
		require.Nil(t, apiErr)
		defer first.Release()
		second, apiErr := acquireRedisChannelCapacity(ctx, peer, channelID, 2)
		require.Nil(t, apiErr)
		defer second.Release()
		_, apiErr = acquireRedisChannelCapacity(ctx, peer, channelID, 2)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
		first.Release()
		replacement, apiErr := acquireRedisChannelCapacity(ctx, peer, channelID, 2)
		require.Nil(t, apiErr)
		defer replacement.Release()
		first.Release()
		_, apiErr = acquireRedisChannelCapacity(ctx, client, channelID, 2)
		require.NotNil(t, apiErr)
	})
	t.Run("same live owner replay preserves its slot before cap and queue checks", func(t *testing.T) {
		replayChannel := channelID + 1
		owner := fmt.Sprintf("%d:0:0:capacity-replay-owner|0", replayChannel)
		otherOwner := fmt.Sprintf("%d:0:0:capacity-other-owner|0", replayChannel)
		key := channelCapacityKey(replayChannel)
		busyKey := channelWaitBusyKey(replayChannel)
		t.Cleanup(func() {
			cleanupChannelCapacityForTest(t, client, replayChannel)
			require.NoError(t, client.Del(ctx, busyKey).Err())
		})
		admitted, err := channelCapacityAdmissionForTest(ctx, client, replayChannel, 1, owner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		require.Len(t, admitted, 5)
		require.EqualValues(t, 1, admitted[0])
		score, err := client.ZScore(ctx, key, owner).Result()
		require.NoError(t, err)
		require.NoError(t, client.PExpire(ctx, key, 15*time.Second).Err())
		replayed, err := channelCapacityAdmissionForTest(ctx, peer, replayChannel, 1, owner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		assert.EqualValues(t, 1, replayed[0], "the occupied slot belongs to this same admitted operation")
		other, err := channelCapacityAdmissionForTest(ctx, peer, replayChannel, 1, otherOwner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		assert.Zero(t, other[0], "a different owner cannot exceed the cap")

		coordinator := newChannelWaitCoordinator(peer)
		coordinator.running = true
		entry := channelWaitTestEntry(72622, ChannelWaitCandidate{ChannelID: replayChannel, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}})
		require.Nil(t, coordinator.register(entry, 1000, 20))
		t.Cleanup(func() { coordinator.remove(entry) })
		position, err := client.ZScore(ctx, channelWaitQueueKey(replayChannel), entry.id).Result()
		require.NoError(t, err)
		probe := map[string]any{"probe": "existing-probe", "probe_until": 123, "until": 456}
		require.NoError(t, client.HSet(ctx, busyKey, probe).Err())
		replayed, err = channelCapacityAdmissionForTest(ctx, peer, replayChannel, 1, owner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		assert.EqualValues(t, 1, replayed[0], "a later waiter cannot invalidate an already admitted owner")
		other, err = channelCapacityAdmissionForTest(ctx, peer, replayChannel, 2, otherOwner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		assert.EqualValues(t, -3, other[0], "a new owner still respects the queue even with spare capacity")
		retainedScore, err := client.ZScore(ctx, key, owner).Result()
		require.NoError(t, err)
		assert.Equal(t, score, retainedScore, "replay confirms ownership without renewing it")
		retainedPosition, err := client.ZScore(ctx, channelWaitQueueKey(replayChannel), entry.id).Result()
		require.NoError(t, err)
		assert.Equal(t, position, retainedPosition, "replay leaves the waiting ticket in place")
		retainedProbe, err := client.HGetAll(ctx, busyKey).Result()
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"probe": "existing-probe", "probe_until": "123", "until": "456"}, retainedProbe)
		ttl, err := client.PTTL(ctx, key).Result()
		require.NoError(t, err)
		assert.Positive(t, ttl)
		assert.LessOrEqual(t, ttl, 15*time.Second, "replay must not extend the key expiry")
		assert.EqualValues(t, 1, client.ZCard(ctx, key).Val())

		require.NoError(t, client.Del(ctx, busyKey).Err())
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: 0, Member: owner}).Err())
		replayed, err = channelCapacityAdmissionForTest(ctx, peer, replayChannel, 2, owner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		assert.EqualValues(t, -4, replayed[0], "an expired owner cannot bypass a waiting request")
		dispatchChannelWaitTest(coordinator)
		var granted channelWaitResult
		select {
		case granted = <-entry.result:
		default:
			t.Fatal("the queued successor was not granted after expiring the old owner")
		}
		require.Nil(t, granted.err)
		require.NotNil(t, granted.grant)
		t.Cleanup(granted.grant.Lease.Release)
		replayed, err = channelCapacityAdmissionForTest(ctx, peer, replayChannel, 1, owner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		assert.EqualValues(t, -4, replayed[0], "an expired owner cannot displace the admitted successor")
		assert.EqualValues(t, 1, client.ZCard(ctx, key).Val())
		_, err = client.ZScore(ctx, key, owner).Result()
		assert.ErrorIs(t, err, redis.Nil)
	})
	t.Run("lost admission reply is replayed by the Redis client without a phantom slot", func(t *testing.T) {
		var loseReply atomic.Bool
		isolated := redis.NewClient(&redis.Options{
			Addr: address, MinRetryBackoff: -1, MaxRetryBackoff: -1,
			Dialer: func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return &capacityLostReplyConn{Conn: conn, reader: bufio.NewReader(conn), loseReply: &loseReply, replyHead: "*5\r\n"}, nil
			},
		})
		t.Cleanup(func() { _ = isolated.Close() })
		require.NoError(t, isolated.Ping(ctx).Err())
		loseReply.Store(true)
		replayChannel := channelID + 2
		lease, apiErr := acquireRedisChannelCapacity(t.Context(), isolated, replayChannel, 1)
		require.Nil(t, apiErr)
		require.NotNil(t, lease)
		t.Cleanup(lease.Release)
		assert.False(t, loseReply.Load(), "the first successful admission reply was lost")
		assert.EqualValues(t, 1, peer.ZCard(ctx, channelCapacityKey(replayChannel)).Val())
		_, apiErr = acquireRedisChannelCapacity(t.Context(), peer, replayChannel, 1)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
		lease.Release()
		assert.Zero(t, peer.ZCard(ctx, channelCapacityKey(replayChannel)).Val(), "release removes the one replayed owner")
		successor, apiErr := acquireRedisChannelCapacity(t.Context(), peer, replayChannel, 1)
		require.Nil(t, apiErr)
		successor.Release()
	})
	t.Run("lost queue registration reply retains the full ticket deadline and FIFO position", func(t *testing.T) {
		var loseReply atomic.Bool
		isolated := redis.NewClient(&redis.Options{
			Addr: address, MinRetryBackoff: -1, MaxRetryBackoff: -1,
			Dialer: func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return &capacityLostReplyConn{Conn: conn, reader: bufio.NewReader(conn), loseReply: &loseReply, replyHead: "*2\r\n"}, nil
			},
		})
		t.Cleanup(func() { _ = isolated.Close() })
		require.NoError(t, isolated.Ping(ctx).Err())
		queuedChannel := channelID + 4
		entry := channelWaitTestEntry(queuedChannel, ChannelWaitCandidate{ChannelID: queuedChannel})
		coordinator := newChannelWaitCoordinator(isolated)
		coordinator.running = true
		loseReply.Store(true)
		require.Nil(t, coordinator.register(entry, 1000, 1))
		t.Cleanup(func() { coordinator.remove(entry) })
		assert.False(t, loseReply.Load(), "the first successful queue registration reply was lost")
		assert.EqualValues(t, 1, peer.ZCard(ctx, channelWaitUserKey(entry.userID)).Val())
		position, err := peer.ZScore(ctx, channelWaitQueueKey(queuedChannel), entry.id).Result()
		require.NoError(t, err)
		expiry, err := peer.ZScore(ctx, channelWaitGlobalKey, entry.id).Result()
		require.NoError(t, err)
		registrationKeys := append([]string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitSequenceKey, channelWaitTicketKey(entry.id)}, entry.queueKeys...)
		registered, err := channelWaitRegisterScript.Run(ctx, peer, registrationKeys, entry.id, time.Hour.Milliseconds(), 1000, 1, entry.sequence, channelCapacityLeaseTTL.Milliseconds(), entry.redisDeadline).Int64Slice()
		require.NoError(t, err)
		assert.Equal(t, []int64{entry.sequence, entry.redisDeadline}, registered, "same ticket retains its original sequence and deadline despite its own per-user queue count")
		assert.Equal(t, position, peer.ZScore(ctx, channelWaitQueueKey(queuedChannel), entry.id).Val())
		assert.Equal(t, expiry, peer.ZScore(ctx, channelWaitGlobalKey, entry.id).Val(), "replay never extends the original queue deadline")
		rejected := coordinator.register(channelWaitTestEntry(entry.userID, entry.candidates...), 1000, 1)
		require.NotNil(t, rejected)
		assert.Equal(t, types.ErrorCodeChannelCapacityQueueFull, rejected.GetErrorCode(), "a new ticket still obeys the queue bound")
	})
	t.Run("lost queued grant replies preserve one slot and the exact probe owner", func(t *testing.T) {
		for _, withProbe := range []bool{false, true} {
			t.Run(fmt.Sprintf("probe=%t", withProbe), func(t *testing.T) {
				var loseReply atomic.Bool
				isolated := redis.NewClient(&redis.Options{
					Addr: address, MinRetryBackoff: -1, MaxRetryBackoff: -1,
					Dialer: func(ctx context.Context, network, address string) (net.Conn, error) {
						conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
						if err != nil {
							return nil, err
						}
						return &capacityLostReplyConn{Conn: conn, reader: bufio.NewReader(conn), loseReply: &loseReply, replyHead: "*2\r\n"}, nil
					},
				})
				t.Cleanup(func() { _ = isolated.Close() })
				require.NoError(t, isolated.Ping(ctx).Err())
				queuedChannel := channelID + 5
				settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}
				entry := channelWaitTestEntry(queuedChannel, ChannelWaitCandidate{ChannelID: queuedChannel, Settings: settings})
				coordinator := newChannelWaitCoordinator(isolated)
				coordinator.running = true
				require.Nil(t, coordinator.register(entry, 1000, 20))
				t.Cleanup(func() { coordinator.remove(entry) })
				if withProbe {
					require.NoError(t, peer.HSet(ctx, channelWaitBusyKey(queuedChannel), "until", 0).Err())
				}
				t.Cleanup(func() { require.NoError(t, peer.Del(ctx, channelWaitBusyKey(queuedChannel)).Err()) })
				loseReply.Store(true)
				dispatchChannelWaitTest(coordinator)
				var result channelWaitResult
				select {
				case result = <-entry.result:
				default:
					t.Fatal("replayed grant did not reach its waiting request")
				}
				require.Nil(t, result.err)
				require.NotNil(t, result.grant)
				lease := result.grant.Lease
				t.Cleanup(lease.Release)
				assert.False(t, loseReply.Load(), "the real Redis grant reply was lost before pipeline retry")
				assert.EqualValues(t, 1, peer.ZCard(ctx, channelCapacityKey(queuedChannel)).Val())
				assert.Zero(t, peer.Exists(ctx, channelWaitReceiptForTest(t, lease.owner)).Val(), "a delivered receipt is cleaned after the pipeline completes")
				assert.Zero(t, peer.ZCard(ctx, channelWaitUserKey(entry.userID)).Val())
				if withProbe {
					assert.Equal(t, lease.owner, lease.waitProbeOwner)
					assert.Equal(t, lease.owner, peer.HGet(ctx, channelWaitBusyKey(queuedChannel), "probe").Val())
				} else {
					assert.Empty(t, lease.waitProbeOwner)
				}
				_, apiErr := acquireRedisChannelCapacity(ctx, peer, queuedChannel, 1)
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
				lease.Release()
				assert.Zero(t, peer.ZCard(ctx, channelCapacityKey(queuedChannel)).Val())
				assert.Empty(t, peer.HGet(ctx, channelWaitBusyKey(queuedChannel), "probe").Val())
			})
		}
	})
	t.Run("queued grant replay cannot renew or revive lost slot and probe ownership", func(t *testing.T) {
		queuedChannel := channelID + 6
		key, busyKey := channelCapacityKey(queuedChannel), channelWaitBusyKey(queuedChannel)
		const attemptOwner = "queue-replay-owner"
		owner := fmt.Sprintf("%d:0:0:%s|0", queuedChannel, attemptOwner)
		receiptKey := channelWaitGrantKey(attemptOwner)
		t.Cleanup(func() {
			cleanupChannelCapacityForTest(t, peer, queuedChannel)
			require.NoError(t, peer.Del(ctx, busyKey, receiptKey).Err())
		})
		coordinator := newChannelWaitCoordinator(client)
		coordinator.running = true
		candidate := ChannelWaitCandidate{ChannelID: queuedChannel, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
		entry := channelWaitTestEntry(queuedChannel, candidate)
		require.Nil(t, coordinator.register(entry, 1000, 20))
		t.Cleanup(func() { coordinator.remove(entry) })
		require.NoError(t, peer.HSet(ctx, busyKey, "until", 0).Err())
		keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), receiptKey, channelCapacityOwnersKey, channelCapacityEpochKey, channelAccountQueueKey(0), channelWaitTicketKey(entry.id)}
		keys = append(keys, entry.queueKeys...)
		keys = append(keys, candidate.queueKey(), candidate.busyKey())
		args := []any{entry.id, attemptOwner, channelCapacityLeaseTTL.Milliseconds(), channelWaitNotifications, entry.sequence, entry.redisDeadline, strings.Join(entry.queueKeys, "\n"), len(entry.queueKeys), 1, 0, owner}
		granted, err := client.Eval(ctx, channelWaitAcquireLua, keys, args...).Int64Slice()
		require.NoError(t, err)
		require.Equal(t, []int64{1, 1}, granted)
		ownedUntil, err := peer.ZScore(ctx, key, owner).Result()
		require.NoError(t, err)
		probe, err := peer.HGetAll(ctx, busyKey).Result()
		require.NoError(t, err)
		require.NoError(t, peer.PExpire(ctx, receiptKey, 15*time.Second).Err())
		next := channelWaitTestEntry(queuedChannel+1, candidate)
		require.Nil(t, coordinator.register(next, 1000, 20))
		t.Cleanup(func() { coordinator.remove(next) })
		position, err := peer.ZScore(ctx, channelWaitQueueKey(queuedChannel), next.id).Result()
		require.NoError(t, err)
		replayed, err := peer.Eval(ctx, channelWaitAcquireLua, keys, args...).Int64Slice()
		require.NoError(t, err)
		assert.Equal(t, granted, replayed)
		assert.Equal(t, ownedUntil, peer.ZScore(ctx, key, owner).Val(), "replay does not renew the capacity lease")
		assert.Equal(t, probe, peer.HGetAll(ctx, busyKey).Val(), "replay does not renew probe ownership")
		assert.Equal(t, position, peer.ZScore(ctx, channelWaitQueueKey(queuedChannel), next.id).Val(), "the later waiter keeps its FIFO position")
		ttl, err := peer.PTTL(ctx, receiptKey).Result()
		require.NoError(t, err)
		assert.Positive(t, ttl)
		assert.LessOrEqual(t, ttl, 15*time.Second, "replay never prolongs the retained receipt")
		for _, lost := range []string{"probe expired", "probe removed", "slot expired"} {
			t.Run(lost, func(t *testing.T) {
				require.NoError(t, peer.ZAdd(ctx, key, &redis.Z{Score: ownedUntil, Member: owner}).Err())
				require.NoError(t, peer.HSet(ctx, busyKey, "probe", owner, "probe_until", probe["probe_until"]).Err())
				switch lost {
				case "probe expired":
					require.NoError(t, peer.HSet(ctx, busyKey, "probe_until", 0).Err())
				case "probe removed":
					require.NoError(t, peer.Del(ctx, busyKey).Err())
				case "slot expired":
					require.NoError(t, peer.ZAdd(ctx, key, &redis.Z{Score: 0, Member: owner}).Err())
				}
				rejected, err := peer.Eval(ctx, channelWaitAcquireLua, keys, args...).Int64Slice()
				require.NoError(t, err)
				assert.Equal(t, []int64{-2, 0}, rejected, "a receipt cannot replace live slot and probe ownership")
				assert.Equal(t, position, peer.ZScore(ctx, channelWaitQueueKey(queuedChannel), next.id).Val())
			})
		}
	})
	t.Run("unconfirmed queued grant cleans only its own slot probe and receipt", func(t *testing.T) {
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		t.Cleanup(func() { _ = isolated.Close() })
		fault := &capacityRedisFaultHook{}
		isolated.AddHook(fault)
		queuedChannel := channelID + 7
		key, busyKey := channelCapacityKey(queuedChannel), channelWaitBusyKey(queuedChannel)
		t.Cleanup(func() { require.NoError(t, peer.Del(ctx, busyKey).Err()) })
		settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)}
		other, apiErr := acquireRedisChannelCapacity(ctx, peer, queuedChannel, 2)
		require.Nil(t, apiErr)
		t.Cleanup(other.Release)
		coordinator := newChannelWaitCoordinator(isolated)
		coordinator.running = true
		entry := channelWaitTestEntry(queuedChannel, ChannelWaitCandidate{ChannelID: queuedChannel, Settings: settings})
		require.Nil(t, coordinator.register(entry, 1000, 20))
		t.Cleanup(func() { coordinator.remove(entry) })
		require.NoError(t, peer.HSet(ctx, busyKey, "until", 0).Err())
		var unconfirmedOwner string
		fault.afterPipeline = func() {
			unconfirmedOwner = peer.HGet(ctx, busyKey, "probe").Val()
		}
		fault.after.Store(true)
		dispatchChannelWaitTest(coordinator)
		var result channelWaitResult
		select {
		case result = <-entry.result:
		default:
			t.Fatal("ambiguous queued grant did not return its terminal error")
		}
		require.Nil(t, result.grant)
		require.NotNil(t, result.err)
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, result.err.GetErrorCode())
		require.NotEmpty(t, unconfirmedOwner, "the lost reply followed an actual Redis grant")
		assert.Zero(t, peer.Exists(ctx, channelWaitReceiptForTest(t, unconfirmedOwner)).Val())
		owners, err := peer.ZRange(ctx, key, 0, -1).Result()
		require.NoError(t, err)
		assert.Equal(t, []string{other.owner}, owners, "failed admission cleanup cannot release another live owner")
		assert.Empty(t, peer.HGet(ctx, busyKey, "probe").Val())
		assert.Zero(t, peer.ZCard(ctx, channelWaitQueueKey(queuedChannel)).Val())
		assert.Zero(t, peer.ZCard(ctx, channelWaitUserKey(entry.userID)).Val())
	})
	t.Run("queued grant cleanup retries only undelivered owners or delivered receipts", func(t *testing.T) {
		for _, unconfirmed := range []bool{true, false} {
			t.Run(fmt.Sprintf("unconfirmed=%t", unconfirmed), func(t *testing.T) {
				output := captureCapacityDiagnostics(t)
				isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
				t.Cleanup(func() { _ = isolated.Close() })
				previousRedis, previousClient := common.RedisEnabled, common.RDB
				common.RedisEnabled, common.RDB = true, peer
				t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
				allowZRem := make(chan struct{})
				var releaseGate sync.Once
				fault := &capacityRedisFaultHook{zremBlocked: make(chan struct{}), allowZRem: allowZRem}
				isolated.AddHook(fault)
				queuedChannel := channelID + 8
				key, busyKey := channelCapacityKey(queuedChannel), channelWaitBusyKey(queuedChannel)
				t.Cleanup(func() { require.NoError(t, peer.Del(ctx, busyKey).Err()) })
				const foreignEntryID = int64(9007199254740993)
				foreign, apiErr := acquireRedisChannelCapacityForEntry(ctx, peer, queuedChannel, 2, foreignEntryID)
				require.Nil(t, apiErr)
				t.Cleanup(foreign.Release)
				coordinator := newChannelWaitCoordinator(isolated)
				coordinator.running = true
				t.Cleanup(func() {
					releaseGate.Do(func() { close(allowZRem) })
					require.Eventually(t, func() bool { return coordinator.cleanupWorkers.Load() == 0 }, 3*time.Second, 10*time.Millisecond, "cleanup finishes before its client and fixture are restored")
				})
				settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)}
				entry := channelWaitTestEntry(queuedChannel, ChannelWaitCandidate{ChannelID: queuedChannel, Settings: settings})
				entryCtx, cancelEntry := context.WithCancel(context.WithValue(ctx, common.RequestIdKey, "capacity-dispatch-cleanup-request"))
				t.Cleanup(cancelEntry)
				entry.ctx, entry.leaseCtx = entryCtx, entryCtx
				require.Nil(t, coordinator.register(entry, 1000, 20))
				t.Cleanup(func() { coordinator.remove(entry) })
				require.NoError(t, peer.HSet(ctx, busyKey, "until", 0).Err())
				var owner string
				fault.afterPipeline = func() {
					owner = peer.HGet(ctx, busyKey, "probe").Val()
					fault.failPipelineOnce.Store(true)
					if unconfirmed {
						fault.holdZRem.Store(true)
					}
				}
				fault.afterPipelineOnce.Store(true)
				fault.after.Store(unconfirmed)
				// Leave diagnostics unwritten until the independent cleanup has
				// progressed, just as a blocked writer must not delay cleanup.
				coordinator.mu.Lock()
				diagnostics := coordinator.dispatchLocked(time.Now())
				coordinator.mu.Unlock()
				var result channelWaitResult
				select {
				case result = <-entry.result:
				default:
					t.Fatal("queued dispatch did not return its terminal result")
				}
				require.NotEmpty(t, owner, "Redis granted an actual owner and probe before cleanup failed")
				assert.NotEqual(t, foreign.owner, owner)
				if unconfirmed {
					require.Nil(t, result.grant)
					require.NotNil(t, result.err)
					assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, result.err.GetErrorCode())
					cancelEntry() // Returning the terminal wait result cancels its parking context.
					select {
					case <-fault.zremBlocked:
					case <-time.After(3 * time.Second):
						t.Fatal("the retry did not reach its exact-owner removal")
					}
					_, err := peer.ZScore(ctx, key, owner).Result()
					require.NoError(t, err, "failed pipeline left the unconfirmed owner for retry")
				} else {
					require.Nil(t, result.err)
					require.NotNil(t, result.grant)
					t.Cleanup(result.grant.Lease.Release)
					assert.Equal(t, result.grant.Lease.owner, owner)
				}
				assert.NotContains(t, output.String(), "phase=queue_acquire", "dispatch never writes diagnostics under the coordinator lock")
				releaseGate.Do(func() { close(allowZRem) })
				require.Eventually(t, func() bool { return coordinator.cleanupWorkers.Load() == 0 }, 3*time.Second, 10*time.Millisecond)
				assert.Zero(t, peer.Exists(ctx, channelWaitReceiptForTest(t, owner)).Val(), "retry removes the exact receipt")
				assert.Zero(t, peer.ZCard(ctx, channelWaitQueueKey(queuedChannel)).Val())
				assert.Zero(t, peer.ZCard(ctx, channelWaitUserKey(entry.userID)).Val())
				_, err := peer.ZScore(ctx, channelWaitGlobalKey, entry.id).Result()
				assert.ErrorIs(t, err, redis.Nil)
				owners, err := peer.ZRange(ctx, key, 0, -1).Result()
				require.NoError(t, err)
				if unconfirmed {
					assert.Equal(t, []string{foreign.owner}, owners, "retry removes only the undelivered owner")
					assert.Empty(t, peer.HGet(ctx, busyKey, "probe").Val())
				} else {
					assert.ElementsMatch(t, []string{foreign.owner, owner}, owners, "receipt cleanup preserves delivered capacity")
					assert.Equal(t, owner, peer.HGet(ctx, busyKey, "probe").Val(), "receipt cleanup preserves the delivered probe")
					assert.NoError(t, result.grant.Lease.Context().Err())
					_, apiErr := acquireRedisChannelCapacity(ctx, peer, queuedChannel, 2)
					require.NotNil(t, apiErr, "receipt cleanup cannot admit overlapping work")
					assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
					result.grant.Lease.Release()
				}
				keySamples := ReadChannelKeyConcurrency(ctx, []int{queuedChannel})
				require.Len(t, keySamples, 1)
				require.NotNil(t, keySamples[foreignEntryID].Current)
				assert.Equal(t, 1, *keySamples[foreignEntryID].Current, "cleanup preserves the foreign per-Key lease")
				logChannelWaitDispatchFailures(diagnostics)
				logged := output.String()
				if unconfirmed {
					assert.Equal(t, 1, strings.Count(logged, "phase=queue_acquire "))
					assert.Contains(t, logged, "| capacity-dispatch-cleanup-request |")
				} else {
					assert.NotContains(t, logged, "phase=queue_acquire")
				}
				assert.NotContains(t, logged, owner)
				assert.NotContains(t, logged, key)
			})
		}
	})
	t.Run("queue and detached renewal diagnostics omit Redis secrets", func(t *testing.T) {
		output := captureCapacityDiagnostics(t)
		const secret = "redis://private-user:capacity-secret@private-redis.invalid/owner-secret"
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		t.Cleanup(func() { _ = isolated.Close() })
		fault := &capacityRedisFaultHook{failure: errors.New(secret)}
		isolated.AddHook(fault)
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, isolated
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		requestCtx, cancel := context.WithCancel(context.WithValue(t.Context(), common.RequestIdKey, "capacity-redis-request"))
		defer cancel()
		diagnosticChannel := channelID + 3
		fault.before.Store(true)
		lease, apiErr := AcquireChannelCapacity(requestCtx, diagnosticChannel, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
		require.Nil(t, lease)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, apiErr.GetErrorCode())
		coordinator := newChannelWaitCoordinator(isolated)
		coordinator.running = true
		entry := channelWaitTestEntry(72623, ChannelWaitCandidate{ChannelID: diagnosticChannel})
		entry.ctx = requestCtx
		queueErr := coordinator.register(entry, 1000, 20)
		require.NotNil(t, queueErr)
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, queueErr.GetErrorCode())
		busyErr := ReportChannelUpstreamBusy(requestCtx, diagnosticChannel, 0)
		require.NotNil(t, busyErr)
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, busyErr.GetErrorCode())
		fault.before.Store(false)
		require.Nil(t, coordinator.register(entry, 1000, 20))
		t.Cleanup(func() {
			fault.before.Store(false)
			require.Eventually(t, func() bool { return coordinator.cleanupWorkers.Load() == 0 }, 3*time.Second, 10*time.Millisecond)
			ticketKeys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitQueueKey(diagnosticChannel), channelWaitTicketKey(entry.id)}
			require.NoError(t, channelWaitRemoveScript.Run(ctx, peer, ticketKeys, entry.id, channelWaitNotifications).Err())
		})
		fault.before.Store(true)
		dispatchChannelWaitTest(coordinator)
		var result channelWaitResult
		select {
		case result = <-entry.result:
		default:
			t.Fatal("the failed queue command did not return its coordination error")
		}
		require.Nil(t, result.grant)
		require.NotNil(t, result.err)
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, result.err.GetErrorCode())

		// A lease's independent control retains only correlation after the
		// caller cancels; the actual renewal still fails closed at its deadline.
		detached := newChannelCapacityLease(requestCtx, diagnosticChannel)
		defer detached.cancel(context.Canceled)
		detached.client, detached.key = isolated, channelCapacityOwnersKey
		detached.renewalBudget = time.Now().Add(channelCapacityLeaseTTL)
		cancel()
		assert.Nil(t, detached.control.Err(), "caller cancellation must not cancel detached ownership")
		assert.True(t, detached.renew(), "a transient command failure retains the existing bounded retry")
		assert.Nil(t, detached.Err())
		detached.renewalBudget = time.Now().Add(-time.Nanosecond)
		assert.False(t, detached.renew())
		require.NotNil(t, detached.Err())
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, detached.Err().GetErrorCode())
		logged := output.String()
		for _, phase := range []string{"admission", "queue_register", "busy_report", "renewal"} {
			assert.Contains(t, logged, "phase="+phase+" error_class=redis_command")
		}
		assert.Contains(t, logged, "phase=queue_acquire error_class=queue_coordination")
		assert.Contains(t, logged, "phase=renewal error_class=renewal_budget_exhausted")
		assert.Equal(t, 6, strings.Count(logged, "| capacity-redis-request |"))
		for _, hidden := range []string{secret, "private-user", "capacity-secret", "private-redis.invalid", "owner-secret", entry.id, channelCapacityKey(diagnosticChannel)} {
			assert.NotContains(t, logged, hidden)
		}
	})
	t.Run("renewal expiry and stale owner", func(t *testing.T) {
		output := captureCapacityDiagnostics(t)
		requestCtx := context.WithValue(ctx, common.RequestIdKey, "capacity-owner-expiry-request")
		clientContext, cancelClient := context.WithCancel(requestCtx)
		defer cancelClient()
		lease, apiErr := acquireRedisChannelCapacity(clientContext, client, channelID, 1)
		require.Nil(t, apiErr)
		defer lease.Release()
		cancelClient()
		now, err := client.Time(ctx).Result()
		require.NoError(t, err)
		require.NoError(t, client.ZAdd(ctx, lease.key, &redis.Z{Score: float64(now.Add(10 * time.Second).UnixMilli()), Member: lease.owner}).Err())
		require.True(t, lease.renew(), "client cancellation does not release a still-running detached submission")
		renewed, err := client.ZScore(ctx, lease.key, lease.owner).Result()
		require.NoError(t, err)
		assert.Greater(t, renewed, float64(now.Add(10*time.Second).UnixMilli()))
		// Expire just this owner deterministically without sleeping.
		require.NoError(t, client.ZAdd(ctx, lease.key, &redis.Z{Score: 0, Member: lease.owner}).Err())
		successor, apiErr := acquireRedisChannelCapacity(ctx, peer, channelID, 1)
		require.Nil(t, apiErr)
		defer successor.Release()
		assert.False(t, lease.renew(), "an expired owner cannot resurrect its lease")
		require.Error(t, lease.Context().Err())
		require.NotNil(t, lease.Err())
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, lease.Err().GetErrorCode())
		logged := output.String()
		assert.Contains(t, logged, "| capacity-owner-expiry-request |")
		assert.Contains(t, logged, "phase=renewal error_class=owner_missing_or_expired")
		assert.NotContains(t, logged, lease.owner)
		assert.NotContains(t, logged, lease.key)
		lease.Release()
		_, apiErr = acquireRedisChannelCapacity(ctx, client, channelID, 1)
		require.NotNil(t, apiErr, "stale owner's cleanup cannot release the successor")
		assert.NoError(t, successor.Context().Err())
	})
	t.Run("coordinator loss cancels and fails closed", func(t *testing.T) {
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		lease, apiErr := acquireRedisChannelCapacity(ctx, isolated, channelID, 1)
		require.Nil(t, apiErr)
		defer func() {
			lease.cancel(context.Canceled)
			<-lease.done
			lease.client = peer
			lease.Release()
		}()
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, client, channelID) })
		require.NoError(t, isolated.Close())
		assert.False(t, lease.renew())
		assert.True(t, errors.Is(lease.Context().Err(), context.Canceled))
		require.NotNil(t, lease.Err())
		_, apiErr = acquireRedisChannelCapacity(ctx, isolated, channelID+1, 1)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
	})
	t.Run("transient and ambiguous renewal preserve confirmed ownership only", func(t *testing.T) {
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		t.Cleanup(func() { _ = isolated.Close() })
		fault := &capacityRedisFaultHook{}
		isolated.AddHook(fault)
		key, owner := channelCapacityKey(channelID), fmt.Sprintf("%d:0:0:%s|0", channelID, t.Name())
		started := time.Now()
		admitted, err := channelCapacityAdmissionForTest(ctx, isolated, channelID, 1, owner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		require.Len(t, admitted, 5)
		require.EqualValues(t, 1, admitted[0])
		// Manual maintenance makes the deadline transitions deterministic; no
		// background timer races the fault injections.
		lease := newChannelCapacityLease(ctx, channelID)
		lease.client, lease.key, lease.owner, lease.done = isolated, key, owner, make(chan struct{})
		close(lease.done)
		lease.renewalBudget = started.Add(channelCapacityLeaseTTL - channelCapacityRenewalSafetyMargin)
		t.Cleanup(lease.Release)
		confirmed := lease.renewalDeadline()
		fault.before.Store(true)
		require.True(t, lease.renew(), "a transient failure inside the confirmed TTL can retry")
		assert.NoError(t, lease.Context().Err())
		assert.Equal(t, confirmed, lease.renewalDeadline())
		fault.before.Store(false)
		fault.after.Store(true)
		require.True(t, lease.renew(), "a successful write with a lost reply remains ambiguous")
		assert.Equal(t, confirmed, lease.renewalDeadline(), "a lost reply cannot extend the confirmed deadline")
		fault.after.Store(false)
		require.True(t, lease.renew(), "a confirmed recovery keeps the same admitted attempt alive")
		assert.NoError(t, lease.Context().Err())
		assert.False(t, lease.renewalDeadline().Before(confirmed))
		lease.renewalBudget = time.Now().Add(-time.Nanosecond)
		fault.before.Store(true)
		assert.False(t, lease.renew(), "unknown renewal must stop before another gateway can reuse its slot")
		require.NotNil(t, lease.Err())
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, lease.Err().GetErrorCode())
		fault.before.Store(false)
		lease.Release()
		successor, apiErr := acquireRedisChannelCapacity(ctx, peer, channelID, 1)
		require.Nil(t, apiErr)
		defer successor.Release()
		lease.Release()
		assert.EqualValues(t, 1, peer.ZCard(ctx, key).Val(), "stale cleanup cannot remove a successor")
	})
	t.Run("expired probe cannot renew or admit overlapping work", func(t *testing.T) {
		output := captureCapacityDiagnostics(t)
		key, owner := channelCapacityKey(channelID), fmt.Sprintf("%d:0:0:%s|0", channelID, t.Name())
		admitted, err := channelCapacityAdmissionForTest(ctx, client, channelID, 1, owner, channelCapacityLeaseTTL).Int64Slice()
		require.NoError(t, err)
		require.Len(t, admitted, 5)
		require.EqualValues(t, 1, admitted[0])
		lease := newChannelCapacityLease(ctx, channelID)
		lease.client, lease.key, lease.owner, lease.done = client, key, owner, make(chan struct{})
		close(lease.done)
		lease.renewalBudget = time.Now().Add(channelCapacityLeaseTTL - channelCapacityRenewalSafetyMargin)
		lease.waitCoordinator, lease.waitProbeOwner = newChannelWaitCoordinator(client), owner
		t.Cleanup(lease.Release)
		require.NoError(t, client.HSet(ctx, channelWaitBusyKey(channelID), "probe", owner, "probe_until", 0).Err())
		t.Cleanup(func() { require.NoError(t, client.Del(ctx, channelWaitBusyKey(channelID)).Err()) })
		assert.False(t, lease.renew(), "probe ownership bounds renewal even when capacity TTL remains")
		require.NotNil(t, lease.Err())
		assert.Contains(t, output.String(), "phase=probe_renewal error_class=owner_missing_or_expired")
		assert.NotContains(t, output.String(), owner)
		renewed, err := channelWaitProbeRenewScript.Run(ctx, client, []string{channelWaitBusyKey(channelID)}, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		assert.Zero(t, renewed, "an expired Redis probe owner must not be resurrected")
	})
	t.Run("unlimited counting with shared coordinator", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		unlimitedChannel := int(time.Now().UnixNano())
		settings := dto.ChannelSettings{}
		first, apiErr := AcquireChannelCapacity(ctx, unlimitedChannel, settings)
		require.Nil(t, apiErr)
		second, apiErr := AcquireChannelCapacity(ctx, unlimitedChannel, settings)
		require.Nil(t, apiErr)
		samples := ReadChannelConcurrency(ctx, []int{unlimitedChannel, channelID})
		require.NotNil(t, samples[unlimitedChannel].Current)
		assert.Equal(t, 2, *samples[unlimitedChannel].Current)
		assert.Equal(t, ChannelConcurrencyScopeCluster, samples[unlimitedChannel].Scope)
		assert.False(t, samples[unlimitedChannel].SampleTime.IsZero())
		assert.Greater(t, samples[unlimitedChannel].SampleTime.UnixMilli(), int64(0))
		stored, err := client.ZCount(ctx, channelCapacityKey(unlimitedChannel), fmt.Sprintf("(%d", samples[unlimitedChannel].SampleTime.UnixMilli()), "+inf").Result()
		require.NoError(t, err)
		assert.Equal(t, int64(2), stored, "the read matches the coordinator count at server time")
		first.Release()
		samples = ReadChannelConcurrency(ctx, []int{unlimitedChannel})
		require.NotNil(t, samples[unlimitedChannel].Current)
		assert.Equal(t, 1, *samples[unlimitedChannel].Current)
		second.Release()
		samples = ReadChannelConcurrency(ctx, []int{unlimitedChannel})
		require.NotNil(t, samples[unlimitedChannel].Current)
		assert.Equal(t, 0, *samples[unlimitedChannel].Current)
		cleanupChannelCapacityForTest(t, client, unlimitedChannel)
	})
	t.Run("unlimited registration failure preserves traffic and an honest sample", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		require.NoError(t, isolated.Close())
		common.RedisEnabled, common.RDB = true, isolated
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		unlimitedChannel := int(time.Now().UnixNano())
		const entryID = int64(710281)
		lease := acquireRequestKeyCapacityForTest(t, t.Context(), unlimitedChannel, entryID, dto.ChannelSettings{})
		release := func() {
			lease.cancel(context.Canceled)
			<-lease.done
			lease.client = peer
			lease.Release()
		}
		defer release()
		assert.NoError(t, lease.Context().Err())
		assert.Nil(t, lease.Err())
		// A sampler with a healthy connection must still report the live owner
		// missing from the count as unavailable, even if its marker write failed.
		common.RDB = client
		samples := ReadChannelConcurrency(ctx, []int{unlimitedChannel})
		assert.Nil(t, samples[unlimitedChannel].Current)
		keySamples := ReadChannelKeyConcurrency(ctx, []int{unlimitedChannel})
		require.Contains(t, keySamples, entryID)
		assert.Nil(t, keySamples[entryID].Current)
		release()
		assert.Empty(t, ReadChannelKeyConcurrency(ctx, []int{unlimitedChannel}))
		samples = ReadChannelConcurrency(ctx, []int{unlimitedChannel})
		require.NotNil(t, samples[unlimitedChannel].Current)
		assert.Equal(t, 0, *samples[unlimitedChannel].Current, "release clears the missing-owner signal")
	})
	t.Run("read is non-mutating and ignores expired owners", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		readChannel := int(time.Now().UnixNano())
		key := channelCapacityKey(readChannel)
		const expiredEntry, liveEntry = int64(9007199254740993), int64(9007199254740994)
		expiredOwner := fmt.Sprintf("%d:0:0:expired-owner|9007199254740993", readChannel)
		liveOwner := fmt.Sprintf("%d:0:0:live-owner|9007199254740994", readChannel)
		unattributedOwner := fmt.Sprintf("%d:0:0:unattributed-owner|0", readChannel)
		liveScore := float64(time.Now().Add(time.Minute).UnixMilli())
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: 0, Member: expiredOwner}).Err())
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: liveScore, Member: liveOwner}).Err())
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: liveScore, Member: unattributedOwner}).Err())
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, client, readChannel) })
		samples := ReadChannelConcurrency(ctx, []int{readChannel})
		require.NotNil(t, samples[readChannel].Current)
		assert.Equal(t, 2, *samples[readChannel].Current, "unexpired attributed and unattributed owners both count in channel totals")
		keySamples := ReadChannelKeyConcurrency(ctx, []int{readChannel})
		require.Len(t, keySamples, 1)
		assert.NotContains(t, keySamples, expiredEntry)
		require.NotNil(t, keySamples[liveEntry].Current)
		assert.Equal(t, 1, *keySamples[liveEntry].Current, "peer entry IDs above 2^53 retain exact identity")
		assert.Equal(t, ChannelConcurrencyScopeCluster, keySamples[liveEntry].Scope)
		score, err := client.ZScore(ctx, key, expiredOwner).Result()
		require.NoError(t, err, "a dashboard read must not reap another process's lease")
		assert.Equal(t, float64(0), score)
		retainedScore, err := client.ZScore(ctx, key, liveOwner).Result()
		require.NoError(t, err)
		assert.Equal(t, liveScore, retainedScore, "sampling never renews a live owner")
	})
	t.Run("coordinator loss is unavailable, not zero", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		t.Cleanup(func() { _ = isolated.Close() })
		common.RedisEnabled, common.RDB = true, isolated
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, client, channelID) })
		const entryID = int64(710231)
		acquireRequestKeyCapacityForTest(t, t.Context(), channelID, entryID, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
		require.NoError(t, isolated.Close())
		samples := ReadChannelConcurrency(ctx, []int{channelID})
		assert.Nil(t, samples[channelID].Current)
		assert.Equal(t, ChannelConcurrencyScopeCluster, samples[channelID].Scope)
		keySamples := ReadChannelKeyConcurrency(ctx, []int{channelID})
		require.Contains(t, keySamples, entryID)
		assert.Nil(t, keySamples[entryID].Current)
		assert.Equal(t, ChannelConcurrencyScopeCluster, keySamples[entryID].Scope)
	})
	t.Run("a live owner missing from the count is re-registered", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		recoveringChannel := int(time.Now().UnixNano())
		const entryID = int64(710261)
		lease := acquireRequestKeyCapacityForTest(t, t.Context(), recoveringChannel, entryID, dto.ChannelSettings{})
		t.Cleanup(func() {
			cleanupChannelCapacityForTest(t, client, recoveringChannel)
		})
		// Simulate the coordinator losing this live owner's entry; the owner is
		// still running, so it must return to the shared count.
		require.NoError(t, client.ZRem(ctx, channelCapacityKey(recoveringChannel), lease.owner).Err())
		assert.True(t, lease.refreshUnlimited(), "a still-running owner re-registers itself")
		keySamples := ReadChannelKeyConcurrency(ctx, []int{recoveringChannel})
		require.NotNil(t, keySamples[entryID].Current)
		assert.Equal(t, 1, *keySamples[entryID].Current, "re-registration restores the same Key owner once")
		samples := ReadChannelConcurrency(ctx, []int{recoveringChannel})
		require.NotNil(t, samples[recoveringChannel].Current)
		assert.Equal(t, 1, *samples[recoveringChannel].Current)
		assert.Equal(t, int64(0), client.ZCard(ctx, channelCapacityMarkerKey(recoveringChannel)).Val(), "recovery leaves no incomplete marker")
		lease.Release()
		assert.Empty(t, ReadChannelKeyConcurrency(ctx, []int{recoveringChannel}))
		samples = ReadChannelConcurrency(ctx, []int{recoveringChannel})
		require.NotNil(t, samples[recoveringChannel].Current)
		assert.Equal(t, 0, *samples[recoveringChannel].Current)
		assert.Equal(t, int64(0), client.ZCard(ctx, channelCapacityMarkerKey(recoveringChannel)).Val())
	})
	t.Run("shared marker never becomes an admission gate", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		lostChannel := int(time.Now().UnixNano())
		member := fmt.Sprintf("%d:0:0:lost-owner|710271", lostChannel)
		require.NoError(t, client.ZAdd(ctx, channelCapacityMarkerKey(lostChannel), &redis.Z{Score: float64(time.Now().Add(time.Minute).UnixMilli()), Member: member}).Err())
		t.Cleanup(func() { _ = client.ZRem(ctx, channelCapacityMarkerKey(lostChannel), member).Err() })
		assert.Nil(t, ReadChannelConcurrency(ctx, []int{lostChannel})[lostChannel].Current)
		lease, apiErr := acquireRedisChannelCapacity(ctx, peer, lostChannel, 1)
		require.Nil(t, apiErr, "telemetry markers are not finite occupancy")
		t.Cleanup(lease.Release)
		lease.Release()
	})
	t.Run("a marker published by another gateway makes the sample incomplete", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		remoteChannel := int(time.Now().UnixNano())
		key, markerKey := channelCapacityKey(remoteChannel), channelCapacityMarkerKey(remoteChannel)
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, client, remoteChannel) })
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(time.Now().Add(time.Minute).UnixMilli()), Member: fmt.Sprintf("%d:0:0:peer-owner|710241", remoteChannel)}).Err())
		samples := ReadChannelConcurrency(ctx, []int{remoteChannel})
		require.NotNil(t, samples[remoteChannel].Current)
		assert.Equal(t, 1, *samples[remoteChannel].Current)
		keySamples := ReadChannelKeyConcurrency(ctx, []int{remoteChannel})
		require.NotNil(t, keySamples[int64(710241)].Current)
		assert.Equal(t, 1, *keySamples[int64(710241)].Current)
		// Another gateway publishes the marker for its own lost owner.
		_, err := channelCapacityMarkerScript.Run(ctx, client, []string{markerKey}, fmt.Sprintf("%d:0:0:peer-lost-owner|0", remoteChannel), channelCapacityMarkerTTL.Milliseconds()).Int()
		require.NoError(t, err)
		samples = ReadChannelConcurrency(ctx, []int{remoteChannel})
		assert.Nil(t, samples[remoteChannel].Current, "a peer's incomplete marker is visible here too")
		assert.Equal(t, ChannelConcurrencyScopeCluster, samples[remoteChannel].Scope)
		keySamples = ReadChannelKeyConcurrency(ctx, []int{remoteChannel})
		require.Contains(t, keySamples, int64(710241))
		assert.Nil(t, keySamples[int64(710241)].Current, "a peer marker invalidates per-Key counts too")
		require.NoError(t, client.ZAdd(ctx, markerKey, &redis.Z{Score: 0, Member: fmt.Sprintf("%d:0:0:peer-lost-owner|0", remoteChannel)}).Err())
		keySamples = ReadChannelKeyConcurrency(ctx, []int{remoteChannel})
		require.NotNil(t, keySamples[int64(710241)].Current)
		assert.Equal(t, 1, *keySamples[int64(710241)].Current)
		markerScore, err := client.ZScore(ctx, markerKey, fmt.Sprintf("%d:0:0:peer-lost-owner|0", remoteChannel)).Result()
		require.NoError(t, err, "sampling ignores expired markers without reaping them")
		assert.Zero(t, markerScore)
	})
	t.Run("release removes an ambiguous owner entry", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		ambiguousChannel := int(time.Now().UnixNano())
		key := channelCapacityKey(ambiguousChannel)
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, client, ambiguousChannel) })
		lease, apiErr := AcquireChannelCapacity(ctx, ambiguousChannel, dto.ChannelSettings{})
		require.Nil(t, apiErr)
		// The owner entry exists even though a lost registration reply means the
		// gateway never observed a success for it.
		lease.telemetryMu.Lock()
		lease.telemetryRegistered = false
		lease.telemetryMu.Unlock()
		lease.Release()
		assert.Equal(t, int64(0), client.ZCard(ctx, key).Val(), "release removes the owner entry it may have written")
		assert.Empty(t, ReadChannelKeyConcurrency(ctx, []int{ambiguousChannel}))
	})
	t.Run("missing script reloads and retries", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		countChannel := int(time.Now().UnixNano())
		key := channelCapacityKey(countChannel)
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(time.Now().Add(time.Minute).UnixMilli()), Member: fmt.Sprintf("%d:0:0:owner|710251", countChannel)}).Err())
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, client, countChannel) })
		require.NoError(t, client.ScriptFlush(ctx).Err())
		keySamples := ReadChannelKeyConcurrency(ctx, []int{countChannel})
		require.NotNil(t, keySamples[int64(710251)].Current, "per-Key reads do not depend on the Redis script cache")
		assert.Equal(t, 1, *keySamples[int64(710251)].Current)
		samples := ReadChannelConcurrency(ctx, []int{countChannel})
		require.NotNil(t, samples[countChannel].Current, "SCRIPT FLUSH is recovered by loading the count script once")
		assert.Equal(t, 1, *samples[countChannel].Current)
	})
	t.Run("failed release retries asynchronously for its owner", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		releaseChannel := int(time.Now().UnixNano())
		key := channelCapacityKey(releaseChannel)
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, peer, releaseChannel) })
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		t.Cleanup(func() { _ = isolated.Close() })
		allowZRem := make(chan struct{})
		var releaseGate sync.Once
		t.Cleanup(func() { releaseGate.Do(func() { close(allowZRem) }) })
		fault := &capacityRedisFaultHook{
			failure:     errors.New("release before-write failure"),
			zremBlocked: make(chan struct{}),
			allowZRem:   allowZRem,
		}
		fault.holdRetryAfterFailure.Store(true)
		isolated.AddHook(fault)
		lease, apiErr := acquireRedisChannelCapacity(ctx, isolated, releaseChannel, 1)
		require.Nil(t, apiErr)
		t.Cleanup(func() {
			releaseGate.Do(func() { close(allowZRem) })
			lease.Release()
			if lease.releaseCleanupDone != nil {
				waitForChannelCapacityReleaseCleanup(t, lease)
			}
		})
		fault.beforeZRem.Store(true)
		releaseDone := make(chan struct{})
		go func() {
			lease.Release()
			close(releaseDone)
		}()
		select {
		case <-fault.zremBlocked:
		case <-time.After(3 * time.Second):
			t.Fatal("owner-specific release retry did not reach its deterministic gate")
		}
		select {
		case <-releaseDone:
		case <-time.After(3 * time.Second):
			t.Fatal("request-path release waited for the retry worker")
		}
		releaseGate.Do(func() { close(allowZRem) })
		waitForChannelCapacityReleaseCleanup(t, lease)
		assert.Zero(t, peer.ZCard(ctx, key).Val())
		successor, apiErr := acquireRedisChannelCapacity(ctx, peer, releaseChannel, 1)
		require.Nil(t, apiErr)
		successor.Release()
	})
	t.Run("expired confirmed deadline still cleans an ambiguously renewed owner", func(t *testing.T) {
		releaseChannel := int(time.Now().UnixNano())
		key, owner := channelCapacityKey(releaseChannel), fmt.Sprintf("%d:0:0:%s|0", releaseChannel, t.Name())
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, peer, releaseChannel) })
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		t.Cleanup(func() { _ = isolated.Close() })
		allowZRem := make(chan struct{})
		var releaseGate sync.Once
		fault := &capacityRedisFaultHook{
			zremBlocked: make(chan struct{}),
			allowZRem:   allowZRem,
		}
		fault.holdRetryAfterFailure.Store(true)
		isolated.AddHook(fault)
		started := time.Now()
		initialTTL := channelCapacityLeaseTTL / 3
		admitted, err := channelCapacityAdmissionForTest(ctx, isolated, releaseChannel, 1, owner, initialTTL).Int64Slice()
		require.NoError(t, err)
		require.Len(t, admitted, 5)
		require.EqualValues(t, 1, admitted[0])
		originalScore, err := peer.ZScore(ctx, key, owner).Result()
		require.NoError(t, err)
		// Drive maintenance explicitly so the lost renewal reply and the old
		// confirmed deadline can be advanced independently without sleeps.
		lease := newChannelCapacityLease(ctx, releaseChannel)
		lease.client, lease.key, lease.owner, lease.done = isolated, key, owner, make(chan struct{})
		close(lease.done)
		lease.renewalBudget = started.Add(initialTTL - channelCapacityRenewalSafetyMargin)
		t.Cleanup(func() {
			fault.after.Store(false)
			fault.beforeZRem.Store(false)
			releaseGate.Do(func() { close(allowZRem) })
			lease.Release()
			if lease.releaseCleanupDone != nil {
				waitForChannelCapacityReleaseCleanup(t, lease)
			}
		})
		require.NoError(t, channelCapacityRenewScript.Load(ctx, isolated).Err())
		confirmed := lease.renewalDeadline()
		fault.after.Store(true)
		require.True(t, lease.renew(), "Redis applied renewal but its acknowledgement was lost")
		fault.after.Store(false)
		assert.Equal(t, confirmed, lease.renewalDeadline(), "an ambiguous reply never extends admitted ownership")
		renewedScore, err := peer.ZScore(ctx, key, owner).Result()
		require.NoError(t, err)
		require.Greater(t, renewedScore, originalScore, "the ambiguous renewal actually extended Redis ownership")
		lease.renewalBudget = time.Now().Add(-time.Second)
		require.False(t, lease.renew(), "the old confirmed deadline still fails closed")
		require.NotNil(t, lease.Err())
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, lease.Err().GetErrorCode())
		fault.beforeZRem.Store(true)
		lease.Release()
		select {
		case <-fault.zremBlocked:
		case <-time.After(3 * time.Second):
			t.Fatal("an expired confirmed deadline prevented ambiguous-owner cleanup")
		}
		_, apiErr := acquireRedisChannelCapacity(ctx, peer, releaseChannel, 1)
		require.NotNil(t, apiErr, "the ambiguously renewed Redis member still occupies capacity")
		assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
		releaseGate.Do(func() { close(allowZRem) })
		waitForChannelCapacityReleaseCleanup(t, lease)
		_, err = peer.ZScore(ctx, key, owner).Result()
		assert.ErrorIs(t, err, redis.Nil, "cleanup removes the live ambiguous owner before Redis expiry")
		successor, apiErr := acquireRedisChannelCapacity(ctx, peer, releaseChannel, 1)
		require.Nil(t, apiErr, "coordinator recovery frees capacity without waiting for the renewed TTL")
		t.Cleanup(successor.Release)
	})
	t.Run("ambiguous release cleanup cannot remove a successor", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		releaseChannel := int(time.Now().UnixNano())
		key := channelCapacityKey(releaseChannel)
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, peer, releaseChannel) })
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		t.Cleanup(func() { _ = isolated.Close() })
		allowZRem := make(chan struct{})
		var releaseGate sync.Once
		t.Cleanup(func() { releaseGate.Do(func() { close(allowZRem) }) })
		fault := &capacityRedisFaultHook{
			zremBlocked: make(chan struct{}),
			allowZRem:   allowZRem,
		}
		isolated.AddHook(fault)
		lease, apiErr := acquireRedisChannelCapacity(ctx, isolated, releaseChannel, 1)
		require.Nil(t, apiErr)
		t.Cleanup(func() {
			releaseGate.Do(func() { close(allowZRem) })
			lease.Release()
			if lease.releaseCleanupDone != nil {
				waitForChannelCapacityReleaseCleanup(t, lease)
			}
		})
		fault.holdAfterZRem.Store(true)
		fault.afterZRem.Store(true)
		lease.Release()
		select {
		case <-fault.zremBlocked:
		case <-time.After(3 * time.Second):
			t.Fatal("ambiguous owner cleanup did not reach its deterministic gate")
		}
		successor, apiErr := acquireRedisChannelCapacity(ctx, peer, releaseChannel, 1)
		require.Nil(t, apiErr)
		t.Cleanup(successor.Release)
		releaseGate.Do(func() { close(allowZRem) })
		waitForChannelCapacityReleaseCleanup(t, lease)
		lease.Release()
		assert.EqualValues(t, 1, peer.ZCard(ctx, key).Val(), "a late release cannot remove a successor owner")
		successor.Release()
	})
	t.Run("unlimited release retries owner and marker cleanup", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled = true
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		releaseChannel := int(time.Now().UnixNano())
		key, markerKey := channelCapacityKey(releaseChannel), channelCapacityMarkerKey(releaseChannel)
		t.Cleanup(func() { cleanupChannelCapacityForTest(t, peer, releaseChannel) })
		isolated := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
		t.Cleanup(func() { _ = isolated.Close() })
		fault := &capacityRedisFaultHook{failure: errors.New("release pipeline failure")}
		isolated.AddHook(fault)
		common.RDB = isolated
		lease, apiErr := AcquireChannelCapacity(ctx, releaseChannel, dto.ChannelSettings{})
		require.Nil(t, apiErr)
		t.Cleanup(func() {
			fault.before.Store(false)
			lease.Release()
			if lease.releaseCleanupDone != nil {
				waitForChannelCapacityReleaseCleanup(t, lease)
			}
		})
		lease.cancel(context.Canceled)
		<-lease.done
		lease.markTelemetryLost()
		require.NoError(t, lease.publishTelemetryMarker())
		assert.Nil(t, ReadChannelConcurrency(ctx, []int{releaseChannel})[releaseChannel].Current)
		fault.before.Store(true)
		lease.Release()
		fault.before.Store(false)
		waitForChannelCapacityReleaseCleanup(t, lease)
		assert.Zero(t, peer.ZCard(ctx, key).Val())
		assert.Zero(t, peer.ZCard(ctx, markerKey).Val())
		require.NotNil(t, ReadChannelConcurrency(ctx, []int{releaseChannel})[releaseChannel].Current)
	})
}
