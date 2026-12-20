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
	"strconv"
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
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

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
				channelPoolPolicies.Lock()
				for id, policy := range channelPoolPolicies.entries {
					if policy.database == database {
						delete(channelPoolPolicies.entries, id)
					}
				}
				channelPoolPolicies.Unlock()
				model.DB = oldDB
				common.SetMainDatabaseType(oldType)
				common.RedisEnabled, common.RDB = oldRedis, oldClient
				require.NoError(t, connection.Close())
			})
			for range 2 {
				require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
			}
			for backendIndex, backend := range []string{"memory", "redis"} {
				t.Run(backend, func(t *testing.T) {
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
							keys := []string{channelCapacityKey(channelID), channelCapacityControlKey(channelID), channelCapacityMarkerKey(channelID)}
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
					if backend == "memory" {
						coordinator.client = nil
					}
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
					// A remote participant stays active without a heartbeat or Redis owner.
					state, err := model.UpdateChannelCapacityParticipant(t.Context(), channelID, "stopped-peer", true, false)
					require.NoError(t, err)
					lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[0])
					require.Nil(t, apiErr)
					leases = append(leases, lease)
					channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
					require.NoError(t, channel.Update())
					peerPool, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
					require.Nil(t, apiErr, "a channel policy edit does not freeze an independent Key pool")
					peerPool.Release()
					lease.Release()
					require.NoError(t, FlushChannelCapacityDrains(t.Context()))
					peerPool, apiErr = AcquireAllocationChannelCapacity(t.Context(), allocations[1])
					require.Nil(t, apiErr, "an old active boot row does not gate new Key-pool admissions")
					peerPool.Release()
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
					require.NotNil(t, apiErr, "the drained generation installs the new cap")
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
					// A confirmed queue migration re-runs the pool pass inside the
					// same dispatch, so the eligible tail pool may be granted in
					// this cycle already. Either way the stale first page must
					// never hide it: a grant may only be the tail allocation.
					if result, granted := pollChannelWaitTestResult(tail); granted {
						require.Nil(t, result.err)
						require.NotNil(t, result.grant)
						assert.Equal(t, allocations[2].EntryID, result.grant.Allocation.EntryID)
						leases = append(leases, result.grant.Lease)
					} else {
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
							// An expired pool ZSET member (for example from a dead/restarted
							// boot) is automatically reaped on admission instead of stalling
							// the pool with 503 channel_capacity_unavailable.
							require.NoError(t, common.RDB.ZAdd(t.Context(), active.poolKey, &redis.Z{Score: 1, Member: active.owner}).Err())
							if queued {
								entry := channelWaitTestEntry(4, ChannelWaitCandidate{ChannelID: channelID, Allocation: allocations[1]})
								require.Nil(t, coordinator.register(entry, 10, 10))
								dispatchChannelWaitTest(coordinator)
								select {
								case result := <-entry.result:
									require.Nil(t, result.err, "expired pool member must self-heal for queued admission")
									require.NotNil(t, result.grant)
									result.grant.Lease.Release()
								default:
									require.FailNow(t, "queued admission did not self-heal after expired pool member")
								}
							} else {
								admitted, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
								require.Nil(t, apiErr, "expired pool member must self-heal on direct admission")
								admitted.Release()
							}
							independent, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[0])
							require.Nil(t, apiErr, "another pool remains unaffected")
							independent.Release()
							active.Release()
							recovered, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
							if recovered != nil {
								leases = append(leases, recovered)
							}
							require.Nil(t, apiErr, "completed owners leave the independent pool available")
							recovered.Release()
						}
					}
				})
			}
		})
	}
}

func TestChannelCapacityPendingHotfixDatabaseMatrix(t *testing.T) {
	require.NoError(t, i18n.Init())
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
			oldRedis, oldClient := common.RedisEnabled, common.RDB
			model.DB = database
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			common.RedisEnabled, common.RDB = false, nil
			t.Cleanup(func() {
				require.NoError(t, FlushChannelCapacityDrains(context.Background()))
				channelPoolPolicies.Lock()
				for id, policy := range channelPoolPolicies.entries {
					if policy.database == database {
						delete(channelPoolPolicies.entries, id)
					}
				}
				channelPoolPolicies.Unlock()
				model.DB = oldDB
				common.SetMainDatabaseType(oldType)
				common.RedisEnabled, common.RDB = oldRedis, oldClient
				require.NoError(t, connection.Close())
			})
			require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
			for _, backend := range []string{"memory", "redis"} {
				t.Run(backend, func(t *testing.T) {
					if backend == "redis" {
						address := os.Getenv("TEST_REDIS_ADDR")
						if address == "" {
							t.Skip("TEST_REDIS_ADDR missing")
						}
						client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
						require.NoError(t, client.Ping(t.Context()).Err())
						common.RedisEnabled, common.RDB = true, client
						t.Cleanup(func() { common.RedisEnabled, common.RDB = false, nil; require.NoError(t, client.Close()) })
					}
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
					allocation, ok := channel.ChannelAllocationByPosition(0)
					require.True(t, ok)
					if common.RDB != nil {
						client := common.RDB
						require.NoError(t, client.HSet(t.Context(), channelCapacityControlKey(channel.Id), "generation", state.Generation, "0:generation", state.Generation, "0:count", 1).Err())
						t.Cleanup(func() {
							require.NoError(t, client.Del(context.Background(), channelCapacityKey(channel.Id), channelCapacityPoolKey(channel.Id, 0), channelCapacityControlKey(channel.Id), channelCapacityMarkerKey(channel.Id)).Err())
						})
					}
					t.Run("dead_boot_does_not_block_admission_or_diagnostic", func(t *testing.T) {
						first, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
						require.Nil(t, apiErr, "SQL pending is advisory even when the old boot never reported drained")
						t.Cleanup(first.Release)
						// A participant row is durable policy metadata, so the traffic
						// path must never write it: P0 admission stays off the SQL row
						// lock and does not resurrect a drained boot.
						var participants int64
						require.NoError(t, database.Model(&model.ChannelCapacityParticipant{}).Where("channel_id = ? AND boot_id = ?", channel.Id, channelPoolPolicies.bootID).Count(&participants).Error)
						assert.Zero(t, participants, "admission must not create a durable participant row")
						var pending model.ChannelCapacityParticipant
						require.NoError(t, database.Where("channel_id = ? AND boot_id = ?", channel.Id, "dead-boot-hotfix").First(&pending).Error)
						assert.True(t, pending.Active, "the retired boot row stays visible for the administrator")
						ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
						defer cancel()
						admission := NewChannelDiagnosticAdmission(ctx, 1)
						defer admission.Close()
						second, apiErr := admission.AcquireAllocation(ctx, allocation, channel.GetSetting())
						require.Nil(t, apiErr, "channel test must leave WaitAllocation with a lease while capacity is free")
						t.Cleanup(second.Release)
						sample := ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
						require.NotNil(t, sample.Current)
						assert.Equal(t, 2, *sample.Current)
						require.NoError(t, database.Transaction(func(tx *gorm.DB) error {
							return model.RetireChannelCapacityParticipantTx(tx, channel.Id, "dead-boot-hotfix", state.Generation)
						}))
						_, apiErr = AcquireAllocationChannelCapacity(t.Context(), allocation)
						require.NotNil(t, apiErr, "real occupied leases still enforce the configured limit")
						assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
					})
					t.Run("off_counts_beyond_limit_and_bypasses_queue", func(t *testing.T) {
						t.Setenv("CHANNEL_CAPACITY_ENFORCEMENT", "off")
						stale := allocation
						stale.Revision++
						_, apiErr := AcquireAllocationChannelCapacity(t.Context(), stale)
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
							leases = append(leases, lease)
						}
						ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
						defer cancel()
						waiter := NewChannelWaiter(ctx, 1)
						defer waiter.Close()
						waiter.maxTotal, waiter.maxUser = 0, 0
						grant, apiErr := waiter.Wait(ctx, []ChannelWaitCandidate{{ChannelID: channel.Id, Settings: channel.GetSetting(), Allocation: allocation}})
						require.Nil(t, apiErr, "off never registers a queue ticket or applies queue bounds")
						leases = append(leases, grant.Lease)
						sample := ReadChannelConcurrency(t.Context(), []int{channel.Id})[channel.Id]
						require.NotNil(t, sample.Current)
						assert.Equal(t, 4, *sample.Current)
						if backend == "redis" {
							client := common.RDB
							common.RDB = nil
							lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
							common.RDB = client
							require.Nil(t, apiErr, "off still serves when counting Redis is unavailable")
							lease.Release()
							assert.NoError(t, leases[0].Context().Err())
						}
					})
				})
			}
		})
	}
}

func TestChannelCapacityLocalLifecycle(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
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
				attributedOwner := fmt.Sprintf("%s|%d", originalOwner, entryA)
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
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
	exerciseChannelKeyConcurrency(t, 71020, ChannelConcurrencyScopeInstance)
}

func TestChannelKeyConcurrencyRejectsStaleAllocationIdentity(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
	const channelID = 71022
	for _, tc := range []struct {
		name       string
		allocation model.ChannelAllocation
	}{
		{name: "missing"},
		{name: "another channel", allocation: model.ChannelAllocation{ChannelID: channelID + 1, EntryID: 710221}},
		{name: "zero entry", allocation: model.ChannelAllocation{ChannelID: channelID}},
		{name: "negative entry", allocation: model.ChannelAllocation{ChannelID: channelID, EntryID: -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
			if tc.allocation.ChannelID > 0 {
				common.SetContextKey(c, constant.ContextKeyChannelAllocation, tc.allocation)
			}
			lease, apiErr := AcquireRequestChannelCapacity(c, channelID)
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
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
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
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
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
		assert.Equal(t, ChannelConcurrencyScopeInstance, samples[channelID].Scope)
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
	const entryID = int64(710111)
	lease := acquireRequestKeyCapacityForTest(t, t.Context(), channelID, entryID, dto.ChannelSettings{})
	assert.True(t, hasLostChannelCapacityOwner(channelID), "a live attempt without a coordinator stays marked until release")
	samples := ReadChannelConcurrency(context.Background(), []int{channelID})
	assert.Nil(t, samples[channelID].Current, "a cluster count that omits a live owner is unavailable, not zero")
	assert.Equal(t, ChannelConcurrencyScopeCluster, samples[channelID].Scope)
	keySamples := ReadChannelKeyConcurrency(t.Context(), []int{channelID})
	require.Contains(t, keySamples, entryID)
	assert.Nil(t, keySamples[entryID].Current, "a known live entry with missing telemetry is unavailable, not zero")
	assert.Equal(t, ChannelConcurrencyScopeCluster, keySamples[entryID].Scope)
	lease.Release()
	assert.Empty(t, ReadChannelKeyConcurrency(t.Context(), []int{channelID}))
	assert.False(t, hasLostChannelCapacityOwner(channelID), "release clears the local lost-owner record")
	samples = ReadChannelConcurrency(context.Background(), []int{channelID})
	assert.Nil(t, samples[channelID].Current, "without a coordinator the cluster sample stays unavailable")
}

func TestChannelCapacityUnlimitedDetachedContinuationKeepsCounting(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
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
	beforePoolRelease     atomic.Bool
	failPipelineOnce      atomic.Bool
	afterPipelineOnce     atomic.Bool
	beforeZRem            atomic.Bool
	afterZRem             atomic.Bool
	holdAfterZRem         atomic.Bool
	holdRetryAfterFailure atomic.Bool
	holdZRem              atomic.Bool
	// holdReleaseEval gates the first EVAL/EVALSHA owner-removal attempt. The
	// dispatch retry deletes its exact owner with the pooled release script,
	// which issues ZREM inside Lua, so a ZREM-only gate never observes it. The
	// ticket-removal script also runs as EVAL but only names queue keys, so the
	// gate matches the script that writes the channel capacity key.
	holdReleaseEval atomic.Bool
	failure         error
	afterPipeline   func()
	zremBlocked     chan struct{}
	allowZRem       <-chan struct{}
}

func (h *capacityRedisFaultHook) releasesChannelCapacity(cmd redis.Cmder) bool {
	for _, arg := range cmd.Args() {
		if key, ok := arg.(string); ok && strings.HasPrefix(key, "new-api:channel-capacity:") {
			return true
		}
	}
	return false
}

// isNodeClaim reports the lazy boot-fence claim issued by
// ensureChannelCapacityNodeClaimed on a fresh Redis client. Fault hooks that
// inject admission or dispatch pipeline reply loss must let this prerequisite
// claim succeed so the target command actually executes.
func (h *capacityRedisFaultHook) isNodeClaim(cmd redis.Cmder) bool {
	for _, arg := range cmd.Args() {
		if key, ok := arg.(string); ok && (strings.HasPrefix(key, channelCapacityNodePrefix) || key == channelCapacityNodesKey) {
			return true
		}
	}
	return false
}

// removesCapacityOwner reports the commands that remove channel-capacity
// owners: a plain ZREM, or the shared release script that issues those ZREMs
// inside Lua. Tests gate the removal of an owner, not the concrete wire
// command, so both paths must be observable.
func (h *capacityRedisFaultHook) removesCapacityOwner(cmd redis.Cmder) bool {
	if cmd.Name() == "zrem" {
		return true
	}
	return (cmd.Name() == "eval" || cmd.Name() == "evalsha") && h.releasesChannelCapacity(cmd)
}

func (h *capacityRedisFaultHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	if (cmd.Name() == "eval" || cmd.Name() == "evalsha") && h.beforePoolRelease.CompareAndSwap(true, false) {
		return ctx, errors.New("pool release before-write failure")
	}
	if h.holdReleaseEval.Load() && (cmd.Name() == "eval" || cmd.Name() == "evalsha") && h.releasesChannelCapacity(cmd) && h.holdReleaseEval.CompareAndSwap(true, false) {
		if h.zremBlocked != nil {
			close(h.zremBlocked)
		}
		<-h.allowZRem
	}
	if h.removesCapacityOwner(cmd) {
		if h.beforeZRem.CompareAndSwap(true, false) {
			if h.holdRetryAfterFailure.Load() {
				h.holdZRem.Store(true)
			}
			if h.failure != nil {
				return ctx, h.failure
			}
			return ctx, context.DeadlineExceeded
		}
		if h.holdZRem.CompareAndSwap(true, false) {
			if h.zremBlocked != nil {
				close(h.zremBlocked)
			}
			<-h.allowZRem
		}
	}
	if h.before.Load() && (cmd.Name() == "eval" || cmd.Name() == "evalsha") && !h.isNodeClaim(cmd) {
		if h.failure != nil {
			return ctx, h.failure
		}
		return ctx, context.DeadlineExceeded
	}
	return ctx, nil
}

func (h *capacityRedisFaultHook) AfterProcess(_ context.Context, cmd redis.Cmder) error {
	if h.removesCapacityOwner(cmd) {
		if h.afterZRem.CompareAndSwap(true, false) {
			if h.holdAfterZRem.Load() {
				h.holdZRem.Store(true)
			}
			return context.DeadlineExceeded
		}
	}
	if h.after.Load() && (cmd.Name() == "eval" || cmd.Name() == "evalsha") && !h.isNodeClaim(cmd) {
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
		const owner = "capacity-replay-owner"
		replayChannel := channelID + 1
		key := channelCapacityKey(replayChannel)
		keys := []string{key, channelWaitQueueKey(replayChannel), channelWaitGlobalKey}
		busyKey := channelWaitBusyKey(replayChannel)
		t.Cleanup(func() { require.NoError(t, client.Del(ctx, key, busyKey).Err()) })
		admitted, err := channelCapacityAcquireScript.Run(ctx, client, keys, 1, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		require.Equal(t, 1, admitted)
		score, err := client.ZScore(ctx, key, owner).Result()
		require.NoError(t, err)
		require.NoError(t, client.PExpire(ctx, key, 15*time.Second).Err())
		replayed, err := channelCapacityAcquireScript.Run(ctx, peer, keys, 1, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		assert.Equal(t, 1, replayed, "the occupied slot belongs to this same admitted operation")
		other, err := channelCapacityAcquireScript.Run(ctx, peer, keys, 1, "capacity-other-owner", channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		assert.Zero(t, other, "a different owner cannot exceed the cap")

		coordinator := newChannelWaitCoordinator(peer)
		coordinator.running = true
		entry := channelWaitTestEntry(72622, ChannelWaitCandidate{ChannelID: replayChannel, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}})
		require.Nil(t, coordinator.register(entry, 1000, 20))
		t.Cleanup(func() { coordinator.remove(entry) })
		position, err := client.ZScore(ctx, channelWaitQueueKey(replayChannel), entry.id).Result()
		require.NoError(t, err)
		probe := map[string]any{"probe": "existing-probe", "probe_until": 123, "until": 456}
		require.NoError(t, client.HSet(ctx, busyKey, probe).Err())
		replayed, err = channelCapacityAcquireScript.Run(ctx, peer, keys, 1, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		assert.Equal(t, 1, replayed, "a later waiter cannot invalidate an already admitted owner")
		other, err = channelCapacityAcquireScript.Run(ctx, peer, keys, 2, "capacity-other-owner", channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		assert.Zero(t, other, "a new owner still respects the queue even with spare capacity")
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
		replayed, err = channelCapacityAcquireScript.Run(ctx, peer, keys, 2, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		assert.Zero(t, replayed, "an expired owner cannot bypass a waiting request")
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
		replayed, err = channelCapacityAcquireScript.Run(ctx, peer, keys, 1, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		assert.Zero(t, replayed, "an expired owner cannot displace the admitted successor")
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
				return &capacityLostReplyConn{Conn: conn, reader: bufio.NewReader(conn), loseReply: &loseReply}, nil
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
				return &capacityLostReplyConn{Conn: conn, reader: bufio.NewReader(conn), loseReply: &loseReply, replyHead: ":"}, nil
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
		registered, err := channelWaitRegisterScript.Run(ctx, peer, []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitSequenceKey, channelWaitQueueKey(queuedChannel)}, entry.id, time.Hour.Milliseconds(), 1000, 1).Int()
		require.NoError(t, err)
		assert.Equal(t, 1, registered, "same ticket is not rejected by its own per-user queue count")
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
				assert.Zero(t, peer.Exists(ctx, channelWaitGrantKey(lease.owner)).Val(), "a delivered receipt is cleaned after the pipeline completes")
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
		const owner = "queue-replay-owner"
		receiptKey := channelWaitGrantKey(owner)
		t.Cleanup(func() { require.NoError(t, peer.Del(ctx, key, busyKey, receiptKey).Err()) })
		coordinator := newChannelWaitCoordinator(client)
		coordinator.running = true
		candidate := ChannelWaitCandidate{ChannelID: queuedChannel, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
		entry := channelWaitTestEntry(queuedChannel, candidate)
		require.Nil(t, coordinator.register(entry, 1000, 20))
		t.Cleanup(func() { coordinator.remove(entry) })
		require.NoError(t, peer.HSet(ctx, busyKey, "until", 0).Err())
		keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), receiptKey, channelWaitQueueKey(queuedChannel), key, busyKey}
		args := []any{entry.id, owner, channelCapacityLeaseTTL.Milliseconds(), channelWaitNotifications, 1}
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
		t.Cleanup(func() { require.NoError(t, peer.Del(ctx, key, busyKey).Err()) })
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
		assert.Zero(t, peer.Exists(ctx, channelWaitGrantKey(unconfirmedOwner)).Val())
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
				t.Cleanup(func() { require.NoError(t, peer.Del(ctx, key, busyKey).Err()) })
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
						fault.holdReleaseEval.Store(true)
					}
				}
				fault.afterPipelineOnce.Store(true)
				fault.after.Store(unconfirmed)
				// Leave diagnostics unwritten until the independent cleanup has
				// progressed, just as a blocked writer must not delay cleanup.
				coordinator.mu.Lock()
				diagnostics := coordinator.dispatchLocked(time.Now(), false)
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
				assert.Zero(t, peer.Exists(ctx, channelWaitGrantKey(owner)).Val(), "retry removes the exact receipt")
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
			require.NoError(t, channelWaitRemoveScript.Run(ctx, peer, []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitQueueKey(diagnosticChannel)}, entry.id, channelWaitNotifications).Err())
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
		detached.client = isolated
		detached.leaseExpiry.Store(time.Now().Add(channelCapacityLeaseTTL).UnixNano())
		cancel()
		assert.Nil(t, detached.control.Err(), "caller cancellation must not cancel detached ownership")
		assert.True(t, detached.renew(), "a transient command failure retains the existing bounded retry")
		assert.Nil(t, detached.Err())
		detached.leaseExpiry.Store(time.Now().Add(channelCapacityRenewalSafetyMargin / 2).UnixNano())
		assert.False(t, detached.renew())
		require.NotNil(t, detached.Err())
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, detached.Err().GetErrorCode())
		logged := output.String()
		for _, phase := range []string{"admission", "queue_register", "queue_acquire", "busy_report", "renewal"} {
			assert.Contains(t, logged, "phase="+phase+" error_class=redis_command")
		}
		assert.Contains(t, logged, "phase=renewal error_class=ownership_deadline")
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
		t.Cleanup(func() { require.NoError(t, client.Del(ctx, lease.key).Err()) })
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
		key, owner := channelCapacityKey(channelID), t.Name()
		started := time.Now()
		admitted, err := channelCapacityAcquireScript.Run(ctx, isolated, []string{key, channelWaitQueueKey(channelID), channelWaitGlobalKey}, 1, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		require.Equal(t, 1, admitted)
		// Manual maintenance makes the deadline transitions deterministic; no
		// background timer races the fault injections.
		lease := newChannelCapacityLease(ctx, channelID)
		lease.client, lease.key, lease.owner, lease.done = isolated, key, owner, make(chan struct{})
		close(lease.done)
		lease.leaseExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
		t.Cleanup(lease.Release)
		confirmed := lease.leaseExpiry.Load()
		fault.before.Store(true)
		require.True(t, lease.renew(), "a transient failure inside the confirmed TTL can retry")
		assert.NoError(t, lease.Context().Err())
		assert.Equal(t, confirmed, lease.leaseExpiry.Load())
		fault.before.Store(false)
		fault.after.Store(true)
		require.True(t, lease.renew(), "a successful write with a lost reply remains ambiguous")
		assert.Equal(t, confirmed, lease.leaseExpiry.Load(), "a lost reply cannot extend the confirmed deadline")
		fault.after.Store(false)
		require.True(t, lease.renew(), "a confirmed recovery keeps the same admitted attempt alive")
		assert.NoError(t, lease.Context().Err())
		assert.GreaterOrEqual(t, lease.leaseExpiry.Load(), confirmed)
		lease.leaseExpiry.Store(time.Now().Add(channelCapacityRenewalSafetyMargin / 2).UnixNano())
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
		key, owner := channelCapacityKey(channelID), t.Name()
		admitted, err := channelCapacityAcquireScript.Run(ctx, client, []string{key, channelWaitQueueKey(channelID), channelWaitGlobalKey}, 1, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
		require.NoError(t, err)
		require.Equal(t, 1, admitted)
		lease := newChannelCapacityLease(ctx, channelID)
		lease.client, lease.key, lease.owner, lease.done = client, key, owner, make(chan struct{})
		close(lease.done)
		lease.leaseExpiry.Store(time.Now().Add(channelCapacityLeaseTTL).UnixNano())
		lease.waitCoordinator, lease.waitProbeOwner = newChannelWaitCoordinator(client), owner
		lease.probeExpiry.Store(time.Now().Add(channelCapacityRenewalSafetyMargin / 2).UnixNano())
		t.Cleanup(lease.Release)
		require.NoError(t, client.HSet(ctx, channelWaitBusyKey(channelID), "probe", owner, "probe_until", 0).Err())
		t.Cleanup(func() { require.NoError(t, client.Del(ctx, channelWaitBusyKey(channelID)).Err()) })
		assert.False(t, lease.renew(), "probe ownership bounds renewal even when capacity TTL remains")
		require.NotNil(t, lease.Err())
		assert.Contains(t, output.String(), "phase=probe_renewal error_class=ownership_deadline")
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
		require.NoError(t, client.Del(ctx, channelCapacityKey(unlimitedChannel)).Err())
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
		const expiredOwner, liveOwner = "expired-owner|9007199254740993", "live-owner|9007199254740994"
		liveScore := float64(time.Now().Add(time.Minute).UnixMilli())
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: 0, Member: expiredOwner}).Err())
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: liveScore, Member: liveOwner}).Err())
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: liveScore, Member: "legacy-unattributed-owner"}).Err())
		t.Cleanup(func() { _ = client.Del(ctx, key).Err() })
		samples := ReadChannelConcurrency(ctx, []int{readChannel})
		require.NotNil(t, samples[readChannel].Current)
		assert.Equal(t, 2, *samples[readChannel].Current, "unexpired attributed and legacy owners both count in channel totals")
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
		t.Cleanup(func() { _ = client.Del(ctx, channelCapacityKey(channelID)).Err() })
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
			_ = client.Del(ctx, channelCapacityKey(recoveringChannel), channelCapacityMarkerKey(recoveringChannel)).Err()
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
		assert.False(t, hasLostChannelCapacityOwner(recoveringChannel))
		lease.Release()
		assert.Empty(t, ReadChannelKeyConcurrency(ctx, []int{recoveringChannel}))
		samples = ReadChannelConcurrency(ctx, []int{recoveringChannel})
		require.NotNil(t, samples[recoveringChannel].Current)
		assert.Equal(t, 0, *samples[recoveringChannel].Current)
		assert.Equal(t, int64(0), client.ZCard(ctx, channelCapacityMarkerKey(recoveringChannel)).Val())
	})
	t.Run("a locally lost live owner forces an unavailable sample", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		lostChannel, healthyChannel := int(time.Now().UnixNano()), int(time.Now().UnixNano())+1
		key := channelCapacityKey(lostChannel)
		t.Cleanup(func() {
			_ = client.Del(ctx, key, channelCapacityKey(healthyChannel)).Err()
			removeLostChannelCapacityOwner(lostChannel)
		})
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(time.Now().Add(time.Minute).UnixMilli()), Member: "lost-owner|710271"}).Err())
		// The shared marker may be unwritable during a coordinator outage, so the
		// local record alone must already make this gateway's sample honest.
		addLostChannelCapacityOwner(lostChannel)
		keySamples := ReadChannelKeyConcurrency(ctx, []int{lostChannel, healthyChannel})
		require.Contains(t, keySamples, int64(710271))
		assert.Nil(t, keySamples[int64(710271)].Current)
		samples := ReadChannelConcurrency(ctx, []int{lostChannel, healthyChannel})
		assert.Nil(t, samples[lostChannel].Current, "an incomplete count is unavailable, not a low number")
		require.NotNil(t, samples[healthyChannel].Current, "an unrelated channel is still sampled")
		assert.Equal(t, 0, *samples[healthyChannel].Current)
		removeLostChannelCapacityOwner(lostChannel)
		keySamples = ReadChannelKeyConcurrency(ctx, []int{lostChannel})
		require.NotNil(t, keySamples[int64(710271)].Current)
		assert.Equal(t, 1, *keySamples[int64(710271)].Current)
		samples = ReadChannelConcurrency(ctx, []int{lostChannel})
		require.NotNil(t, samples[lostChannel].Current)
		assert.Equal(t, 1, *samples[lostChannel].Current)
	})
	t.Run("a marker published by another gateway makes the sample incomplete", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		remoteChannel := int(time.Now().UnixNano())
		key, markerKey := channelCapacityKey(remoteChannel), channelCapacityMarkerKey(remoteChannel)
		t.Cleanup(func() { _ = client.Del(ctx, key, markerKey).Err() })
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(time.Now().Add(time.Minute).UnixMilli()), Member: "peer-owner|710241"}).Err())
		samples := ReadChannelConcurrency(ctx, []int{remoteChannel})
		require.NotNil(t, samples[remoteChannel].Current)
		assert.Equal(t, 1, *samples[remoteChannel].Current)
		keySamples := ReadChannelKeyConcurrency(ctx, []int{remoteChannel})
		require.NotNil(t, keySamples[int64(710241)].Current)
		assert.Equal(t, 1, *keySamples[int64(710241)].Current)
		// Another gateway publishes the marker for its own lost owner.
		_, err := channelCapacityMarkerScript.Run(ctx, client, []string{markerKey}, "peer-lost-owner", channelCapacityMarkerTTL.Milliseconds()).Int()
		require.NoError(t, err)
		samples = ReadChannelConcurrency(ctx, []int{remoteChannel})
		assert.Nil(t, samples[remoteChannel].Current, "a peer's incomplete marker is visible here too")
		assert.Equal(t, ChannelConcurrencyScopeCluster, samples[remoteChannel].Scope)
		keySamples = ReadChannelKeyConcurrency(ctx, []int{remoteChannel})
		require.Contains(t, keySamples, int64(710241))
		assert.Nil(t, keySamples[int64(710241)].Current, "a peer marker invalidates per-Key counts too")
		require.NoError(t, client.ZAdd(ctx, markerKey, &redis.Z{Score: 0, Member: "peer-lost-owner"}).Err())
		keySamples = ReadChannelKeyConcurrency(ctx, []int{remoteChannel})
		require.NotNil(t, keySamples[int64(710241)].Current)
		assert.Equal(t, 1, *keySamples[int64(710241)].Current)
		markerScore, err := client.ZScore(ctx, markerKey, "peer-lost-owner").Result()
		require.NoError(t, err, "sampling ignores expired markers without reaping them")
		assert.Zero(t, markerScore)
	})
	t.Run("release removes an ambiguous owner entry", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		ambiguousChannel := int(time.Now().UnixNano())
		key := channelCapacityKey(ambiguousChannel)
		t.Cleanup(func() { _ = client.Del(ctx, key, channelCapacityMarkerKey(ambiguousChannel)).Err() })
		lease, apiErr := AcquireChannelCapacity(ctx, ambiguousChannel, dto.ChannelSettings{})
		require.Nil(t, apiErr)
		// The owner entry exists even though a lost registration reply means the
		// gateway never observed a success for it.
		lease.telemetryMu.Lock()
		lease.telemetryRegistered = false
		lease.telemetryMu.Unlock()
		lease.Release()
		assert.Equal(t, int64(0), client.ZCard(ctx, key).Val(), "release removes the owner entry it may have written")
		assert.False(t, hasLostChannelCapacityOwner(ambiguousChannel))
	})
	t.Run("missing script reloads and retries", func(t *testing.T) {
		previousRedis, previousClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
		countChannel := int(time.Now().UnixNano())
		key := channelCapacityKey(countChannel)
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(time.Now().Add(time.Minute).UnixMilli()), Member: "owner|710251"}).Err())
		t.Cleanup(func() { _ = client.Del(ctx, key).Err() })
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
		t.Cleanup(func() { _ = peer.Del(ctx, key).Err() })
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
		key, owner := channelCapacityKey(releaseChannel), t.Name()
		t.Cleanup(func() { _ = peer.Del(ctx, key).Err() })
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
		admitted, err := channelCapacityAcquireScript.Run(ctx, isolated, []string{key, channelWaitQueueKey(releaseChannel), channelWaitGlobalKey}, 1, owner, initialTTL.Milliseconds()).Int()
		require.NoError(t, err)
		require.Equal(t, 1, admitted)
		originalScore, err := peer.ZScore(ctx, key, owner).Result()
		require.NoError(t, err)
		// Drive maintenance explicitly so the lost renewal reply and the old
		// confirmed deadline can be advanced independently without sleeps.
		lease := newChannelCapacityLease(ctx, releaseChannel)
		lease.client, lease.key, lease.owner, lease.done = isolated, key, owner, make(chan struct{})
		close(lease.done)
		lease.leaseExpiry.Store(started.Add(initialTTL).UnixNano())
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
		confirmed := lease.leaseExpiry.Load()
		fault.after.Store(true)
		require.True(t, lease.renew(), "Redis applied renewal but its acknowledgement was lost")
		fault.after.Store(false)
		assert.Equal(t, confirmed, lease.leaseExpiry.Load(), "an ambiguous reply never extends admitted ownership")
		renewedScore, err := peer.ZScore(ctx, key, owner).Result()
		require.NoError(t, err)
		require.Greater(t, renewedScore, originalScore, "the ambiguous renewal actually extended Redis ownership")
		lease.leaseExpiry.Store(time.Now().Add(-time.Second).UnixNano())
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
		t.Cleanup(func() { _ = peer.Del(ctx, key).Err() })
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
		t.Cleanup(func() { _ = peer.Del(ctx, key, markerKey).Err() })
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
		assert.True(t, hasLostChannelCapacityOwner(releaseChannel))
		fault.before.Store(true)
		lease.Release()
		fault.before.Store(false)
		waitForChannelCapacityReleaseCleanup(t, lease)
		assert.Zero(t, peer.ZCard(ctx, key).Val())
		assert.Zero(t, peer.ZCard(ctx, markerKey).Val())
		assert.False(t, hasLostChannelCapacityOwner(releaseChannel))
	})
}

// TestChannelCapacityAdmissionIgnoresChannelRowLock proves admission never
// depends on a channels row lock: while another connection holds the SQLite
// writer reservation (the closest SQLite analogue of SELECT ... FOR UPDATE),
// unlimited and limited acquisitions must return immediately instead of
// blocking or failing with channel_capacity_unavailable.
func TestChannelCapacityAdmissionIgnoresChannelRowLock(t *testing.T) {
	require.NoError(t, i18n.Init())
	database, err := gorm.Open(sqlite.Open(t.TempDir()+"/rowlock.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	connection, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, connection.Close()) })
	oldDB, oldType := model.DB, common.MainDatabaseType()
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	model.DB, common.RedisEnabled, common.RDB = database, false, nil
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = oldDB
		common.SetMainDatabaseType(oldType)
		common.RedisEnabled, common.RDB = oldRedis, oldClient
		channelPoolPolicies.Lock()
		for id, policy := range channelPoolPolicies.entries {
			if policy.database == database {
				delete(channelPoolPolicies.entries, id)
			}
		}
		channelPoolPolicies.Unlock()
	})
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
	channel := model.Channel{Id: int(time.Now().UnixNano()), Key: "unlimited\nlimited", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
	require.NoError(t, channel.Insert())
	t.Cleanup(func() {
		for _, row := range []any{&model.ChannelCapacityParticipant{}, &model.ChannelCapacityPolicy{}, &model.ChannelKeyEntry{}, &model.Ability{}} {
			require.NoError(t, database.Where("channel_id = ?", channel.Id).Delete(row).Error)
		}
		require.NoError(t, database.Delete(&model.Channel{}, channel.Id).Error)
	})
	require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[0]).Update("max_concurrent_requests", 0).Error)
	require.NoError(t, database.First(&channel, channel.Id).Error)
	unlimited, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	require.NotNil(t, unlimited.MaxConcurrentRequests)
	limited, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok)
	require.Nil(t, limited.MaxConcurrentRequests)

	// Warm up one admission so this boot's participant registration (one
	// metadata insert per boot) is done before the lock is held. The row lock
	// must not block steady-state admission.
	warm, apiErr := AcquireAllocationChannelCapacity(t.Context(), unlimited)
	require.Nil(t, apiErr)
	warm.Release()

	holder, err := connection.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = holder.Close() })
	_, err = holder.ExecContext(t.Context(), "BEGIN IMMEDIATE")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = holder.ExecContext(context.Background(), "ROLLBACK") })

	for _, tc := range []struct {
		name       string
		allocation model.ChannelAllocation
	}{
		{"unlimited", unlimited},
		{"limited", limited},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		lease, apiErr := AcquireAllocationChannelCapacity(ctx, tc.allocation)
		cancel()
		require.NotNil(t, lease, tc.name)
		if apiErr != nil {
			t.Logf("%s: %+v", tc.name, apiErr)
		}
		lease.Release()
	}
}

// TestChannelCapacityPolicyNeverReadsSnapshotOrLocks guards the admission
// hot path against regressions back to synchronous snapshot reads or row
// locks: channel_capacity_policy.go resolves the read-only admission snapshot
// and channel_key_wait.go never takes a database lock.
func TestChannelCapacityPolicyNeverReadsSnapshotOrLocks(t *testing.T) {
	sources := map[string][]string{
		"channel_capacity_policy.go": {"ReadChannelKeyEntriesForAdmission"},
		"channel_key_wait.go":        {},
	}
	for file, required := range sources {
		content, err := os.ReadFile(file)
		require.NoError(t, err)
		source := string(content)
		assert.NotContains(t, source, "ReadChannelKeyEntriesSnapshot", file)
		assert.NotContains(t, source, "lockForUpdate", file)
		for _, call := range required {
			assert.Contains(t, source, call, file)
		}
	}
}

// TestChannelCapacityStalePendingAndDeadBootsDoNotBlock seeds durable
// participants and a pending fingerprint left by dead boots. Unlimited and
// limited admission, queued grants and configuration changes must all take
// effect immediately without waiting for any boot to drain.
func TestChannelCapacityStalePendingAndDeadBootsDoNotBlock(t *testing.T) {
	require.NoError(t, i18n.Init())
	database, err := gorm.Open(sqlite.Open(t.TempDir()+"/stale.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	connection, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, connection.Close()) })
	oldDB, oldType := model.DB, common.MainDatabaseType()
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	model.DB, common.RedisEnabled, common.RDB = database, false, nil
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = oldDB
		common.SetMainDatabaseType(oldType)
		common.RedisEnabled, common.RDB = oldRedis, oldClient
		channelPoolPolicies.Lock()
		for id, policy := range channelPoolPolicies.entries {
			if policy.database == database {
				delete(channelPoolPolicies.entries, id)
			}
		}
		channelPoolPolicies.Unlock()
	})
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
	channel := model.Channel{Id: int(time.Now().UnixNano()), Key: "independent\nshared", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
	require.NoError(t, channel.Insert())
	t.Cleanup(func() {
		for _, row := range []any{&model.ChannelCapacityParticipant{}, &model.ChannelCapacityPolicy{}, &model.ChannelKeyEntry{}, &model.Ability{}} {
			require.NoError(t, database.Where("channel_id = ?", channel.Id).Delete(row).Error)
		}
		require.NoError(t, database.Delete(&model.Channel{}, channel.Id).Error)
	})
	require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[0]).Update("max_concurrent_requests", 1).Error)
	// entry 1 keeps the default NULL max_concurrent_requests, i.e. inherits the
	// channel limit (shared pool).
	// Dead boots left active participant rows and a pending drain behind.
	for _, boot := range []string{"dead-boot-a", "dead-boot-b", "dead-boot-c"} {
		_, err := model.UpdateChannelCapacityParticipant(t.Context(), channel.Id, boot, true, false)
		require.NoError(t, err)
	}
	require.NoError(t, database.Model(&model.ChannelCapacityPolicy{}).Where("channel_id = ?", channel.Id).Update("pending_fingerprint", "stale").Error)
	require.NoError(t, database.First(&channel, channel.Id).Error)
	independent, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	shared, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok)

	first, apiErr := AcquireAllocationChannelCapacity(t.Context(), independent)
	require.Nil(t, apiErr, "a pending fingerprint from dead boots must not reject admission")
	t.Cleanup(first.Release)
	_, apiErr = AcquireAllocationChannelCapacity(t.Context(), independent)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
	first.Release()

	if err := database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[0]).Update("max_concurrent_requests", 0).Error; err != nil {
		require.NoError(t, err)
	}
	require.NoError(t, database.First(&channel, channel.Id).Error)
	independent, ok = channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	require.NotNil(t, independent.MaxConcurrentRequests)
	sharedNow, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok)
	shared = sharedNow
	for range 2 {
		lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), shared)
		require.Nil(t, apiErr, "configuration changes apply to the next request immediately")
		t.Cleanup(lease.Release)
	}
	_, apiErr = AcquireAllocationChannelCapacity(t.Context(), shared)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
}

// TestChannelCapacityRedisStaleLeaseSelfHeals proves the live TTL ZSET is the
// only source of truth: expired lease members and dirty durable control fields
// (generation/count hashes written by old builds) are ignored and cleaned up
// on admission instead of returning channel_capacity_unavailable.
func TestChannelCapacityRedisStaleLeaseSelfHeals(t *testing.T) {
	address := os.Getenv("TEST_REDIS_ADDR")
	if address == "" {
		t.Skip("TEST_REDIS_ADDR missing")
	}
	require.NoError(t, i18n.Init())
	client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, client.Ping(t.Context()).Err())
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
	database, err := gorm.Open(sqlite.Open(t.TempDir()+"/redis-heal.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	connection, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, connection.Close()) })
	oldDB, oldType := model.DB, common.MainDatabaseType()
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = oldDB
		common.SetMainDatabaseType(oldType)
		channelPoolPolicies.Lock()
		for id, policy := range channelPoolPolicies.entries {
			if policy.database == database {
				delete(channelPoolPolicies.entries, id)
			}
		}
		channelPoolPolicies.Unlock()
	})
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
	channel := model.Channel{Id: int(time.Now().UnixNano()), Key: "heal-key", Models: "m", Group: "default", Status: common.ChannelStatusEnabled}
	channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
	require.NoError(t, channel.Insert())
	t.Cleanup(func() {
		for _, row := range []any{&model.ChannelCapacityParticipant{}, &model.ChannelCapacityPolicy{}, &model.ChannelKeyEntry{}, &model.Ability{}} {
			require.NoError(t, database.Where("channel_id = ?", channel.Id).Delete(row).Error)
		}
		require.NoError(t, database.Delete(&model.Channel{}, channel.Id).Error)
	})
	allocation, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	ctx := t.Context()
	poolKey := channelCapacityPoolKey(channel.Id, 0)
	require.NoError(t, client.Del(ctx, channelCapacityKey(channel.Id), poolKey, channelCapacityControlKey(channel.Id), channelCapacityMarkerKey(channel.Id)).Err())
	t.Cleanup(func() {
		_ = client.Del(context.Background(), channelCapacityKey(channel.Id), poolKey, channelCapacityControlKey(channel.Id), channelCapacityMarkerKey(channel.Id)).Err()
	})
	// Expired dead-boot lease members in the live ZSETs.
	require.NoError(t, client.ZAdd(ctx, channelCapacityKey(channel.Id), &redis.Z{Score: 1, Member: "dead-boot|0"}).Err())
	require.NoError(t, client.ZAdd(ctx, poolKey, &redis.Z{Score: 1, Member: "dead-boot|0"}).Err())
	// Dirty durable control hash old builds used for generation/count rejection.
	require.NoError(t, client.HSet(ctx, channelCapacityControlKey(channel.Id), "generation", 7, "0:generation", 7, "0:count", 1).Err())
	leases := make([]*ChannelCapacityLease, 0, 2)
	for range 2 {
		lease, apiErr := AcquireAllocationChannelCapacity(ctx, allocation)
		require.Nil(t, apiErr, "expired leases and dirty control fields must not reject admission")
		leases = append(leases, lease)
	}
	_, apiErr := AcquireAllocationChannelCapacity(ctx, allocation)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelCapacitySaturated, apiErr.GetErrorCode())
	for _, lease := range leases {
		lease.Release()
	}
	again, apiErr := AcquireAllocationChannelCapacity(ctx, allocation)
	require.Nil(t, apiErr, "released slots are immediately reusable")
	again.Release()
}

func TestChannelPoolReleaseRetriesAfterRedisFailure(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	ctx := t.Context()
	const channelID = 91002
	pool := channelCapacityPool{channelID: channelID, entryID: 42}
	totalKey := channelCapacityKey(channelID)
	poolKey := channelCapacityPoolKey(channelID, pool.entryID)
	owner := "node-a-boot-a-owner|42"
	expiresAt := time.Now().Add(channelCapacityLeaseTTL).UnixMilli()
	require.NoError(t, client.ZAdd(ctx, totalKey, &redis.Z{Score: float64(expiresAt), Member: owner}).Err())
	require.NoError(t, client.ZAdd(ctx, poolKey, &redis.Z{Score: float64(expiresAt), Member: owner}).Err())

	fault := &capacityRedisFaultHook{}
	require.NoError(t, channelPoolReleaseScript.Load(ctx, client).Err(), "fault injection must exercise the cached EVALSHA release path")
	fault.beforePoolRelease.Store(true)
	client.AddHook(fault)
	lease := newChannelCapacityLease(ctx, channelID)
	lease.client, lease.key, lease.poolKey, lease.owner, lease.pool = client, totalKey, poolKey, owner, &pool
	lease.done = make(chan struct{})
	close(lease.done)
	lease.leaseExpiry.Store(time.Now().Add(channelCapacityLeaseTTL).UnixNano())
	lease.Release()
	waitForChannelCapacityReleaseCleanup(t, lease)

	assert.Zero(t, client.ZCard(ctx, totalKey).Val(), "failed pool cleanup retries its exact channel member")
	assert.Zero(t, client.ZCard(ctx, poolKey).Val(), "failed pool cleanup retries its exact pool member")
	admitted, err := channelPoolAcquireScript.Run(ctx, client, []string{totalKey, poolKey, "new-api:channel-wait:pool:91002:42", channelWaitGlobalKey}, 1, "successor|42", channelCapacityLeaseTTL.Milliseconds()).Int()
	require.NoError(t, err)
	assert.Equal(t, 1, admitted, "the slot is reusable after the failed release is cleaned")
}

func TestChannelPoolRedisScriptsRenewQueueAndUnlimitedSwitch(t *testing.T) {
	server := miniredis.RunT(t)
	now := time.Now().UTC().Truncate(time.Second)
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()

	totalKey := "new-api:channel-capacity:91001"
	poolKey := "new-api:channel-capacity-pool:91001:42"
	controlKey := "new-api:channel-capacity-policy:91001"
	queueKey := "new-api:channel-wait:pool:91001:42"
	globalKey := "new-api:channel-wait:active"

	// Owners are boot-identified c1 members. Each owner's node fence must name
	// its own boot, so use one node per boot.
	bootA, bootB := uuid.NewString(), uuid.NewString()
	const nodeA, nodeB = "aaaa0001", "aaaa0002"
	ownerFor := func(node, boot string, entryID int) string {
		return "c1:" + node + ":" + boot + ":" + uuid.NewString() + "|" + fmt.Sprint(entryID)
	}
	currentA, _, _, _ := channelCapacityNodeKeys(nodeA, bootA)
	currentB, _, _, _ := channelCapacityNodeKeys(nodeB, bootB)
	require.NoError(t, client.Set(ctx, currentA, bootA, 0).Err())
	require.NoError(t, client.Set(ctx, currentB, bootB, 0).Err())
	ownerA, ownerB := ownerFor(nodeA, bootA, 42), ownerFor(nodeB, bootB, 42)

	// 1. Live unlimited lease in totalKey must NEVER cause -2 (503) when the
	// pool switches to limited.
	require.NoError(t, client.ZAdd(ctx, totalKey, &redis.Z{Score: float64(now.Add(30 * time.Second).UnixMilli()), Member: ownerA}).Err())
	admitted, err := channelPoolAcquireScript.Run(ctx, client, []string{totalKey, poolKey, queueKey, globalKey}, 2, ownerB, int64(30000)).Int()
	require.NoError(t, err)
	assert.Equal(t, 1, admitted, "active unlimited lease in totalKey must not reject limited pool admission with -2")

	// 2. Live FIFO waiter in KEYS[3]/KEYS[4] must prevent a newcomer from cutting
	// ahead even when pool capacity is not yet full.
	require.NoError(t, client.ZAdd(ctx, queueKey, &redis.Z{Score: 1, Member: "ticket-1"}).Err())
	require.NoError(t, client.ZAdd(ctx, globalKey, &redis.Z{Score: float64(now.Add(10 * time.Second).UnixMilli()), Member: "ticket-1"}).Err())
	cut, err := channelPoolAcquireScript.Run(ctx, client, []string{totalKey, poolKey, queueKey, globalKey}, 2, ownerFor(nodeB, bootB, 43), int64(30000)).Int()
	require.NoError(t, err)
	assert.Equal(t, 0, cut, "newcomer must not cut ahead of a live queued waiter in KEYS[3]/KEYS[4]")

	// 3. channelPoolRenewScript must check KEYS[3] (control hash), never KEYS[2]
	// (pool ZSET), so renewal succeeds without WRONGTYPE and still stops when
	// the boot is explicitly retired on controlKey.
	renewed, err := channelPoolRenewScript.Run(ctx, client, []string{totalKey, poolKey, controlKey}, ownerB, int64(30000), bootB).Int()
	require.NoError(t, err)
	assert.Equal(t, 1, renewed, "active pool lease renewal must succeed without WRONGTYPE")

	require.NoError(t, client.HSet(ctx, controlKey, "retired:"+bootB, "1").Err())
	fenced, err := channelPoolRenewScript.Run(ctx, client, []string{totalKey, poolKey, controlKey}, ownerB, int64(30000), bootB).Int()
	require.NoError(t, err)
	assert.Equal(t, 0, fenced, "retired boot in controlKey must fence renewal")

	// 4. channelPoolWaitAcquireLua receipt replay must check KEYS[i+1] (poolKey)
	// for limited grants and KEYS[i+2] (totalKey) for unlimited grants, and
	// unlimited grants must succeed even when totalKey already has live members.
	receiptKey := "new-api:channel-wait:grant:wait-owner"
	busyKey := "new-api:channel-wait:pool-busy:91001:42"
	userKey := "new-api:channel-wait:user:7"
	require.NoError(t, client.ZAdd(ctx, userKey, &redis.Z{Score: float64(now.Add(10 * time.Second).UnixMilli()), Member: "ticket-1"}).Err())
	res, err := client.Eval(ctx, channelPoolWaitAcquireLua,
		[]string{globalKey, userKey, receiptKey, queueKey, poolKey, totalKey, busyKey},
		"ticket-1", ownerB, int64(30000), channelWaitNotifications, bootB, 2, 42,
	).Int64Slice()
	require.NoError(t, err)
	require.Equal(t, []int64{1, 0}, res, "queued limited grant must succeed")

	// Replay the same receipt -> must confirm {1, 0} by inspecting poolKey (KEYS[i+1]).
	replayed, err := client.Eval(ctx, channelPoolWaitAcquireLua,
		[]string{globalKey, userKey, receiptKey, queueKey, poolKey, totalKey, busyKey},
		"ticket-1", ownerB, int64(30000), channelWaitNotifications, bootB, 2, 42,
	).Int64Slice()
	require.NoError(t, err)
	require.Equal(t, []int64{1, 0}, replayed, "limited grant receipt replay must confirm live poolKey member")

	// Unlimited queued grant with existing live member in totalKey must succeed (never {-2, 0}) and replay cleanly.
	unlimQueue := "new-api:channel-wait:pool:91001:0"
	unlimPool := "new-api:channel-capacity-pool:91001:0"
	unlimReceipt := "new-api:channel-wait:grant:unlim-owner"
	require.NoError(t, client.ZAdd(ctx, unlimQueue, &redis.Z{Score: 2, Member: "ticket-2"}).Err())
	require.NoError(t, client.ZAdd(ctx, globalKey, &redis.Z{Score: float64(now.Add(10 * time.Second).UnixMilli()), Member: "ticket-2"}).Err())
	require.NoError(t, client.ZAdd(ctx, userKey, &redis.Z{Score: float64(now.Add(10 * time.Second).UnixMilli()), Member: "ticket-2"}).Err())
	unlimOwner := ownerFor(nodeB, bootB, 0)
	unlimRes, err := client.Eval(ctx, channelPoolWaitAcquireLua,
		[]string{globalKey, userKey, unlimReceipt, unlimQueue, unlimPool, totalKey, busyKey},
		"ticket-2", unlimOwner, int64(30000), channelWaitNotifications, bootB, 0, 42,
	).Int64Slice()
	require.NoError(t, err)
	require.Equal(t, []int64{1, 0}, unlimRes, "unlimited queued grant must succeed even when totalKey has live members")

	unlimReplay, err := client.Eval(ctx, channelPoolWaitAcquireLua,
		[]string{globalKey, userKey, unlimReceipt, unlimQueue, unlimPool, totalKey, busyKey},
		"ticket-2", unlimOwner, int64(30000), channelWaitNotifications, bootB, 0, 42,
	).Int64Slice()
	require.NoError(t, err)
	require.Equal(t, []int64{1, 0}, unlimReplay, "unlimited grant receipt replay must confirm live totalKey member")
}

// newConcurrencySnapshotFixture creates a three-Key channel (inherited,
// explicit-zero and independent limit 1) on a positive shared limit and returns
// the channel with its allocations in position order.
func newConcurrencySnapshotFixture(t *testing.T, channelID int) (*model.Channel, []model.ChannelAllocation) {
	t.Helper()
	previousDB := model.DB
	t.Cleanup(func() { model.DB = previousDB })
	database, err := gorm.Open(sqlite.Open(t.TempDir()+"/observability.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := database.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	model.DB = database
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))

	channel := model.Channel{Id: channelID, Key: "inherited\nzero\nindependent", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(10)})
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { _ = database.Delete(&model.Channel{}, channelID).Error })
	require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[1]).Update("max_concurrent_requests", 0).Error)
	require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[2]).Update("max_concurrent_requests", 1).Error)
	require.NoError(t, database.First(&channel, channelID).Error)
	allocations := make([]model.ChannelAllocation, 3)
	for i := range allocations {
		allocated, ok := channel.ChannelAllocationByPosition(i)
		require.True(t, ok)
		allocations[i] = allocated
	}
	return &channel, allocations
}

// TestChannelCapacitySnapshotIsConsistent pins that the channel total, shared
// pool and per-Key counts come from one observation over one allocation list:
// independent and shared-inherited holders keep their own counts, an
// inconsistent local snapshot is wholly unknown instead of zero-filled, a Key
// that never took a lease reads a real zero, and a Redis read error is unknown.
func TestChannelCapacitySnapshotIsConsistent(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
	const channelID = 91002
	_, allocations := newConcurrencySnapshotFixture(t, channelID)
	listed := make([]ChannelConcurrencyKeyAllocation, 0, len(allocations))
	for _, allocation := range allocations {
		listed = append(listed, ChannelConcurrencyKeyAllocation{EntryID: allocation.EntryID, MaxConcurrentRequests: allocation.MaxConcurrentRequests})
	}
	observations := func() map[int]ChannelConcurrencySnapshotEntry {
		return ReadChannelConcurrencySnapshot(t.Context(), []int{channelID}, map[int][]ChannelConcurrencyKeyAllocation{channelID: listed})
	}

	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			var client *redis.Client
			if backend == "redis" {
				server := miniredis.RunT(t)
				server.SetTime(time.Now().UTC())
				client = redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
				t.Cleanup(func() { _ = client.Close() })
				common.RedisEnabled, common.RDB = true, client
				t.Cleanup(func() { common.RedisEnabled, common.RDB = false, nil })
			} else {
				common.RedisEnabled, common.RDB = false, nil
			}
			leases := make([]*ChannelCapacityLease, 0, 3)
			for _, allocation := range allocations {
				lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
				require.Nil(t, apiErr)
				leases = append(leases, lease)
			}
			t.Cleanup(func() {
				for _, lease := range leases {
					lease.Release()
				}
			})

			observation := observations()[channelID]
			require.NotNil(t, observation.Total)
			assert.Equal(t, 3, *observation.Total, "one attempt per Key in the channel set")
			require.NotNil(t, observation.Shared)
			assert.Equal(t, 1, *observation.Shared, "only the inherited Key holds the shared pool")
			require.Len(t, observation.Keys, 3)
			for index, key := range observation.Keys {
				assert.Equal(t, allocations[index].EntryID, key.EntryID)
				require.NotNil(t, key.Current)
				assert.Equal(t, 1, *key.Current, "each Key reads its own admitting pool")
			}
			assert.NotZero(t, observation.SampleTime.UnixMilli())

			leases[0].Release()
			observation = observations()[channelID]
			require.NotNil(t, observation.Total)
			assert.Equal(t, 2, *observation.Total)
			require.NotNil(t, observation.Shared)
			assert.Equal(t, 0, *observation.Shared, "a released shared holder reads a real zero")
			assert.Equal(t, 0, *observation.Keys[0].Current, "a released Key reads a real zero")
			assert.Equal(t, 1, *observation.Keys[1].Current)
			assert.Equal(t, 1, *observation.Keys[2].Current)

			for _, lease := range leases {
				lease.Release()
			}
			idle := observations()[channelID]
			require.NotNil(t, idle.Total)
			assert.Equal(t, 0, *idle.Total)
			require.NotNil(t, idle.Shared)
			assert.Equal(t, 0, *idle.Shared)
			for index, key := range idle.Keys {
				require.NotNil(t, key.Current, "every active Key reads a real zero when idle")
				assert.Equal(t, 0, *key.Current, "Key %d", index)
			}

			if backend == "redis" {
				// An incomplete marker makes the whole reading unknown.
				grace := time.Now().Add(time.Minute)
				require.NoError(t, client.ZAdd(t.Context(), channelCapacityMarkerKey(channelID), &redis.Z{Score: float64(grace.UnixMilli()), Member: "lost|1"}).Err())
				unknown := observations()[channelID]
				assert.Nil(t, unknown.Total)
				assert.Nil(t, unknown.Shared)
				for _, key := range unknown.Keys {
					assert.Nil(t, key.Current, "an incomplete reading has no partial Key counts")
				}
				require.NoError(t, client.ZRem(t.Context(), channelCapacityMarkerKey(channelID), "lost|1").Err())

				// A coordinator read error is unknown, never a zero.
				common.RDB = nil
				failed := observations()[channelID]
				assert.Nil(t, failed.Total)
				assert.Nil(t, failed.Shared)
				for _, key := range failed.Keys {
					assert.Nil(t, key.Current)
				}
				common.RDB = client
			}
		})
	}

	t.Run("memory inconsistency is wholly unknown", func(t *testing.T) {
		common.RedisEnabled, common.RDB = false, nil
		independent, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[2])
		require.Nil(t, apiErr)
		inherited, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[0])
		require.Nil(t, apiErr)
		t.Cleanup(func() {
			independent.Release()
			inherited.Release()
		})

		// Simulate a writer seen between its total update and its pool update:
		// the independent holder is still inside its release. Each injection is
		// restored before the real leases release, so cleanup returns the maps
		// to zero instead of propagating an injected imbalance.
		localChannelCapacity.Lock()
		localChannelCapacity.active[channelID]--
		localChannelCapacity.Unlock()
		inconsistent := observations()[channelID]
		assert.Nil(t, inconsistent.Total)
		assert.Nil(t, inconsistent.Shared)
		assert.Nil(t, inconsistent.Keys[0].Current, "an unavailable reading keeps every Key unknown, never zero-filled")
		require.Len(t, inconsistent.Keys, 3)
		localChannelCapacity.Lock()
		localChannelCapacity.active[channelID]++
		localChannelCapacity.Unlock()

		// The Key could not be attributed to its channel total while the total
		// matches the pool and attributed counts: one holder sits in the total
		// without a stable Key.
		localChannelCapacity.Lock()
		saved := localChannelCapacity.activeEntries[channelID][allocations[0].EntryID]
		delete(localChannelCapacity.activeEntries[channelID], allocations[0].EntryID)
		localChannelCapacity.Unlock()
		unattributed := observations()[channelID]
		assert.Nil(t, unattributed.Total)
		for _, key := range unattributed.Keys {
			assert.Nil(t, key.Current, "an unattributed holder makes every Key row unknown")
		}
		localChannelCapacity.Lock()
		localChannelCapacity.activeEntries[channelID][allocations[0].EntryID] = saved
		localChannelCapacity.Unlock()

		// The Key was counted but the channel total was not yet incremented.
		localChannelCapacity.Lock()
		localChannelCapacity.activeEntries[channelID][allocations[1].EntryID] = 1
		localChannelCapacity.Unlock()
		unattributed = observations()[channelID]
		assert.Nil(t, unattributed.Total)
		assert.Nil(t, unattributed.Shared)
		for _, key := range unattributed.Keys {
			assert.Nil(t, key.Current)
		}
		localChannelCapacity.Lock()
		delete(localChannelCapacity.activeEntries[channelID], allocations[1].EntryID)
		localChannelCapacity.Unlock()
	})
}

// TestChannelCapacitySnapshotListsUnusedKeyAsZero pins that a Key that is
// active but has never held a lease in the process reads a real zero, the
// same count the channel total shows when only other Keys hold it.
func TestChannelCapacitySnapshotListsUnusedKeyAsZero(t *testing.T) {
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
	const channelID = 91003
	_, allocations := newConcurrencySnapshotFixture(t, channelID)
	listed := make([]ChannelConcurrencyKeyAllocation, 0, len(allocations))
	for _, allocation := range allocations {
		listed = append(listed, ChannelConcurrencyKeyAllocation{EntryID: allocation.EntryID, MaxConcurrentRequests: allocation.MaxConcurrentRequests})
	}
	independent, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[2])
	require.Nil(t, apiErr)
	t.Cleanup(independent.Release)

	snapshot := ReadChannelConcurrencySnapshot(t.Context(), []int{channelID}, map[int][]ChannelConcurrencyKeyAllocation{channelID: listed})[channelID]
	require.NotNil(t, snapshot.Total)
	assert.Equal(t, 1, *snapshot.Total)
	require.Len(t, snapshot.Keys, 3)
	assert.Equal(t, 0, *snapshot.Keys[0].Current, "an idle inherited Key reads a real zero")
	assert.Equal(t, 0, *snapshot.Keys[1].Current, "an idle unlimited Key reads a real zero")
	assert.Equal(t, 1, *snapshot.Keys[2].Current)
}

// TestChannelCapacitySnapshotSinglePools pins the pool shapes a single Key
// allocation can produce: an independent-only Key=1 channel reads total 1 and
// shared 0 (never unknown), an inherited-only and an explicit-zero-only channel
// read their counted attempts, and a legacy channel-path attempt without a Key
// is counted in the shared pool. A partially published local pool or
// attribution is reported wholly unknown.
func TestChannelCapacitySnapshotSinglePools(t *testing.T) {
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })
	const channelID = 91004
	_, allocations := newConcurrencySnapshotFixture(t, channelID)
	independentOnly := []ChannelConcurrencyKeyAllocation{{EntryID: allocations[2].EntryID, MaxConcurrentRequests: allocations[2].MaxConcurrentRequests}}
	inheritedOnly := []ChannelConcurrencyKeyAllocation{{EntryID: allocations[0].EntryID, MaxConcurrentRequests: allocations[0].MaxConcurrentRequests}}
	zeroOnly := []ChannelConcurrencyKeyAllocation{{EntryID: allocations[1].EntryID, MaxConcurrentRequests: allocations[1].MaxConcurrentRequests}}
	read := func(listed []ChannelConcurrencyKeyAllocation) ChannelConcurrencySnapshotEntry {
		return ReadChannelConcurrencySnapshot(t.Context(), []int{channelID}, map[int][]ChannelConcurrencyKeyAllocation{channelID: listed})[channelID]
	}

	t.Run("independent key only", func(t *testing.T) {
		lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[2])
		require.Nil(t, apiErr)
		t.Cleanup(lease.Release)
		snapshot := read(independentOnly)
		require.NotNil(t, snapshot.Total, "total 1 with shared 0 is a complete reading")
		assert.Equal(t, 1, *snapshot.Total)
		require.NotNil(t, snapshot.Shared)
		assert.Equal(t, 0, *snapshot.Shared)
		require.Len(t, snapshot.Keys, 1)
		require.NotNil(t, snapshot.Keys[0].Current)
		assert.Equal(t, 1, *snapshot.Keys[0].Current)

		// A pool decrement without its attribution is a partially published
		// release: the whole reading is unknown.
		localChannelPools.Lock()
		localChannelPools.active[channelCapacityPool{channelID: channelID, entryID: allocations[2].EntryID}]--
		localChannelPools.Unlock()
		inconsistent := read(independentOnly)
		assert.Nil(t, inconsistent.Total)
		assert.Nil(t, inconsistent.Shared)
		for _, key := range inconsistent.Keys {
			assert.Nil(t, key.Current)
		}
		localChannelPools.Lock()
		localChannelPools.active[channelCapacityPool{channelID: channelID, entryID: allocations[2].EntryID}]++
		localChannelPools.Unlock()
	})

	t.Run("inherited key only", func(t *testing.T) {
		lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[0])
		require.Nil(t, apiErr)
		t.Cleanup(lease.Release)
		snapshot := read(inheritedOnly)
		require.NotNil(t, snapshot.Total)
		assert.Equal(t, 1, *snapshot.Total)
		require.NotNil(t, snapshot.Shared)
		assert.Equal(t, 1, *snapshot.Shared)
		require.Len(t, snapshot.Keys, 1)
		require.NotNil(t, snapshot.Keys[0].Current)
		assert.Equal(t, 1, *snapshot.Keys[0].Current)

		// An attribution dropped while the total still counts it is unknown.
		localChannelCapacity.Lock()
		localChannelCapacity.activeEntries[channelID][allocations[0].EntryID]--
		localChannelCapacity.Unlock()
		inconsistent := read(inheritedOnly)
		assert.Nil(t, inconsistent.Total)
		localChannelCapacity.Lock()
		localChannelCapacity.activeEntries[channelID][allocations[0].EntryID]++
		localChannelCapacity.Unlock()
	})

	t.Run("explicit zero key only", func(t *testing.T) {
		lease, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocations[1])
		require.Nil(t, apiErr)
		t.Cleanup(lease.Release)
		snapshot := read(zeroOnly)
		require.NotNil(t, snapshot.Total)
		assert.Equal(t, 1, *snapshot.Total)
		require.NotNil(t, snapshot.Shared)
		assert.Equal(t, 0, *snapshot.Shared)
		require.Len(t, snapshot.Keys, 1)
		require.NotNil(t, snapshot.Keys[0].Current)
		assert.Equal(t, 1, *snapshot.Keys[0].Current)
	})

	t.Run("channel path without key", func(t *testing.T) {
		lease, apiErr := AcquireChannelCapacity(t.Context(), channelID, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(4)})
		require.Nil(t, apiErr)
		t.Cleanup(lease.Release)
		for _, listed := range [][]ChannelConcurrencyKeyAllocation{nil, independentOnly, inheritedOnly} {
			snapshot := read(listed)
			require.NotNil(t, snapshot.Total, "a channel-path attempt without a Key is a complete reading")
			assert.Equal(t, 1, *snapshot.Total)
			require.NotNil(t, snapshot.Shared)
			assert.Equal(t, 1, *snapshot.Shared)
			for _, key := range snapshot.Keys {
				require.NotNil(t, key.Current)
				assert.Equal(t, 0, *key.Current)
			}
		}
	})
}

// TestChannelKeyCapacityReleaseSymmetry pins that every lease returns exactly
// the slots it registered: two holders of one Key release one at a time and
// the Key reads 1 then 0, for direct and queued admission on both the local
// maps and the Redis coordinator. A Key's pool is never left negative and a
// released holder never drains its successor.
func TestChannelCapacityReleaseSymmetry(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })

	for backendIndex, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			channelID := 91006 + backendIndex
			if backend == "redis" {
				server := miniredis.RunT(t)
				server.SetTime(time.Now().UTC())
				client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
				t.Cleanup(func() { _ = client.Close() })
				common.RedisEnabled, common.RDB = true, client
			} else {
				common.RedisEnabled, common.RDB = false, nil
			}

			_, allocations := newConcurrencySnapshotFixture(t, channelID)
			// Two holders must fit in the independent Key's own pool.
			require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("id = ?", allocations[2].EntryID).Update("max_concurrent_requests", 2).Error)
			var channel model.Channel
			require.NoError(t, model.DB.First(&channel, channelID).Error)
			updated, ok := channel.ChannelAllocationByPosition(2)
			require.True(t, ok)
			allocations[2] = updated

			listed := make([]ChannelConcurrencyKeyAllocation, 0, len(allocations))
			for _, allocation := range allocations {
				listed = append(listed, ChannelConcurrencyKeyAllocation{EntryID: allocation.EntryID, MaxConcurrentRequests: allocation.MaxConcurrentRequests})
			}
			readKey := func(entryID int64) *int {
				snapshot := ReadChannelConcurrencySnapshot(t.Context(), []int{channelID}, map[int][]ChannelConcurrencyKeyAllocation{channelID: listed})[channelID]
				for _, key := range snapshot.Keys {
					if key.EntryID == entryID {
						return key.Current
					}
				}
				return nil
			}

			for index, shape := range []string{"inherited", "explicit-zero", "independent"} {
				t.Run("direct/"+shape, func(t *testing.T) {
					allocation := allocations[index]
					first, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
					require.Nil(t, apiErr)
					second, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
					require.Nil(t, apiErr)
					current := readKey(allocation.EntryID)
					require.NotNil(t, current)
					assert.Equal(t, 2, *current, "two holders of one Key read 2")
					first.Release()
					current = readKey(allocation.EntryID)
					require.NotNil(t, current)
					assert.Equal(t, 1, *current, "releasing one of two holders leaves 1")
					second.Release()
					current = readKey(allocation.EntryID)
					require.NotNil(t, current)
					assert.Equal(t, 0, *current, "releasing the second holder returns 0, never a negative count")
				})
			}

			t.Run("queued", func(t *testing.T) {
				allocation := allocations[2]
				first, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
				require.Nil(t, apiErr)
				second, apiErr := AcquireAllocationChannelCapacity(t.Context(), allocation)
				require.Nil(t, apiErr)
				coordinator := newChannelWaitCoordinator(common.RDB)
				coordinator.running = true
				entry := channelWaitTestEntry(1, ChannelWaitCandidate{ChannelID: channelID, Allocation: allocation})
				require.Nil(t, coordinator.register(entry, 100, 100))
				t.Cleanup(func() { coordinator.remove(entry) })
				dispatchChannelWaitTest(coordinator)
				assert.Empty(t, entry.result, "a full Key pool queues its waiter")
				first.Release()
				dispatchChannelWaitTest(coordinator)
				var result channelWaitResult
				select {
				case result = <-entry.result:
				default:
					require.FailNow(t, "the queued waiter did not acquire the freed Key slot")
				}
				require.Nil(t, result.err)
				require.NotNil(t, result.grant)
				grant := result.grant.Lease
				current := readKey(allocation.EntryID)
				require.NotNil(t, current)
				assert.Equal(t, 2, *current, "the surviving holder plus the queued grant read 2")
				second.Release()
				current = readKey(allocation.EntryID)
				require.NotNil(t, current)
				assert.Equal(t, 1, *current, "the queued grant keeps its own slot after the earlier holder releases")
				grant.Release()
				current = readKey(allocation.EntryID)
				require.NotNil(t, current)
				assert.Equal(t, 0, *current, "the queued grant's release returns its slot exactly once")
			})
		})
	}
}

// TestChannelCapacityRedisLeaseRenewsAcrossOldTTL proves that a healthy peer
// lease keeps its exact score while renewing across the original 30s TTL, so
// the manual refresh never mistakes a live gateway for a dead one.
func TestChannelCapacityRedisLeaseRenewsAcrossOldTTL(t *testing.T) {
	server := miniredis.RunT(t)
	now := time.Now().UTC().Truncate(time.Second)
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), DB: 14, MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	previousRedis, previousClient, previousNodeName := common.RedisEnabled, common.RDB, common.NodeName
	common.RedisEnabled, common.RDB = true, client
	common.NodeName = fmt.Sprintf("refresh-renewal-%d", now.UnixNano())
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB, common.NodeName = previousRedis, previousClient, previousNodeName
	})
	require.NoError(t, i18n.Init())
	channelID := int(now.UnixNano()%1_000_000) + 770_000
	require.NoError(t, InitChannelCapacityNode(t.Context()))
	node := channelCapacityNodeHex()
	boot := channelPoolPolicies.bootID
	current, boots, seen, owners := channelCapacityNodeKeys(node, boot)
	capacityKey := channelCapacityKey(channelID)
	nodeSet := channelCapacityNodePrefix + node + ":set:" + capacityKey + ":owners"
	t.Cleanup(func() {
		ctx := context.Background()
		require.NoError(t, client.Del(ctx, current, boots, seen, owners, channelCapacityNodeSetsKey(node), nodeSet).Err())
		require.NoError(t, client.SRem(ctx, channelCapacityNodesKey, node).Err())
		require.NoError(t, client.SRem(ctx, channelCapacitySetsKey, capacityKey).Err())
	})
	key := channelCapacityKey(channelID)
	settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)}
	lease, apiErr := AcquireChannelCapacity(t.Context(), channelID, settings)
	require.Nil(t, apiErr)
	owner := lease.owner
	require.NotEmpty(t, owner)
	t.Cleanup(func() {
		require.NoError(t, client.Del(context.Background(), key, channelCapacityMarkerKey(channelID)).Err())
	})
	t.Cleanup(func() {
		lease.Release()
		require.NoError(t, ShutdownChannelCapacityNode(context.Background()))
	})
	initial, err := client.ZScore(t.Context(), key, owner).Result()
	require.NoError(t, err)
	assert.Greater(t, initial, float64(now.UnixMilli()), "the fresh owner must expire after the simulated clock")
	for step := range 3 {
		elapsed := time.Duration(step+1) * channelCapacityLeaseTTL / 2
		server.FastForward(channelCapacityLeaseTTL / 2)
		server.SetTime(now.Add(elapsed))
		before, err := client.ZScore(t.Context(), key, owner).Result()
		require.NoError(t, err, "step %d: the healthy owner must still exist before renewal", step)
		require.True(t, lease.renew(), "step %d: a healthy peer renews through the old TTL boundary", step)
		renewed, err := client.ZScore(t.Context(), key, owner).Result()
		require.NoError(t, err)
		assert.Greater(t, renewed, before, "step %d: renewal extends the same owner score", step)
		result, err := ReconcileChannelCapacity(t.Context())
		require.NoError(t, err, "shared reconciliation must preserve the healthy renewed lease at step %d", step)
		assert.Zero(t, result.ExpiredOwners)
		assert.Zero(t, result.RetiredBootOwners)
		assert.Equal(t, renewed, client.ZScore(t.Context(), key, owner).Val(), "manual reconciliation does not rewrite a healthy owner score")
		indexTuple, err := common.Marshal([]string{key, owner})
		require.NoError(t, err)
		assert.Equal(t, renewed, client.ZScore(t.Context(), owners, string(indexTuple)).Val(), "the owner index renews with the live lease")
		assert.Equal(t, renewed, client.ZScore(t.Context(), nodeSet, owner).Val(), "the node-set index renews with the live lease")
		assert.Equal(t, boot, client.Get(t.Context(), current).Val(), "refresh keeps the current healthy boot fence")
	}
	limit := int64(channelCapacityLeaseTTL / time.Millisecond)
	assert.Greater(t, client.ZScore(t.Context(), key, owner).Val(), initial+float64(limit), "the renewed score passed the original TTL")
	assert.Equal(t, []string{owner}, client.ZRange(t.Context(), key, 0, -1).Val(), "healthy owner records stay exact")
}

// newConcurrencyGroupTestChannel builds a three-Key multi-key channel whose
// first two Keys share group 1 (limit 2) and whose third Key keeps an
// independent pool (limit 1). Keys 1 and 2 must share one pool identity
// (-1); Key 3 uses its own positive entry ID.
func newConcurrencyGroupTestChannel(t *testing.T, channelID int, groupLimit, independentLimit int) model.Channel {
	t.Helper()
	database, err := gorm.Open(sqlite.Open(t.TempDir()+"/groups.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.ChannelKeyEntry{}, &model.Ability{}, &model.Option{}))
	previousDB, previousType := model.DB, common.MainDatabaseType()
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.RedisEnabled, common.RDB = previousRedis, previousClient
		channelPoolPolicies.Lock()
		for id, policy := range channelPoolPolicies.entries {
			if policy.database == database {
				delete(channelPoolPolicies.entries, id)
			}
		}
		channelPoolPolicies.Unlock()
		require.NoError(t, sqlDB.Close())
	})
	channel := model.Channel{Id: channelID, Type: 1, Name: t.Name(), Key: "group-key-a\ngroup-key-b\nindependent-key",
		Models: "m", Group: "default", Status: common.ChannelStatusEnabled,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 3}}
	channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(9)})
	require.NoError(t, channel.Insert())
	require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[2]).Update("max_concurrent_requests", independentLimit).Error)
	channel.ChannelInfo.ConcurrencyGroups = []model.ChannelConcurrencyGroup{{ID: 1, Name: "Shared", MaxConcurrentRequests: groupLimit}}
	channel.ChannelInfo.ConcurrencyGroupSequence = 1
	channel.ChannelInfo.KeyConcurrencyGroups = map[string]int64{
		strconv.FormatInt(channel.KeyEntryIDs[0], 10): 1,
		strconv.FormatInt(channel.KeyEntryIDs[1], 10): 1,
	}
	require.NoError(t, database.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("channel_info", channel.ChannelInfo).Error)
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	model.InitChannelCache()
	return *loaded
}

func TestChannelConcurrencyGroupSharesPoolAcrossKeys(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, backend := range []string{"memory", "miniredis"} {
		t.Run(backend, func(t *testing.T) {
			channel := newConcurrencyGroupTestChannel(t, 72001, 2, 1)
			if backend == "miniredis" {
				server := miniredis.RunT(t)
				client := redis.NewClient(&redis.Options{Addr: server.Addr()})
				require.NoError(t, client.Ping(t.Context()).Err())
				common.RedisEnabled, common.RDB = true, client
				t.Cleanup(func() { require.NoError(t, client.Close()) })
			} else {
				common.RedisEnabled, common.RDB = false, nil
			}
			memberA, ok := channel.ChannelAllocationByPosition(0)
			require.True(t, ok)
			memberB, ok := channel.ChannelAllocationByPosition(1)
			require.True(t, ok)
			independent, ok := channel.ChannelAllocationByPosition(2)
			require.True(t, ok)
			require.Equal(t, int64(-1), memberA.CapacityPoolID())
			require.Equal(t, int64(-1), memberB.CapacityPoolID())

			ctx := context.Background()
			first, apiErr := AcquireAllocationChannelCapacity(ctx, memberA)
			require.Nil(t, apiErr)
			second, apiErr := AcquireAllocationChannelCapacity(ctx, memberB)
			require.Nil(t, apiErr)
			// Third admission to the same shared group is saturated, whichever
			// member asks for it: the two Keys share one limit of 2.
			_, apiErr = AcquireAllocationChannelCapacity(ctx, memberA)
			require.NotNil(t, apiErr)
			assert.True(t, IsChannelCapacityError(apiErr))
			assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
			// A group member never spends the channel pool's slots.
			channelSample := ReadChannelConcurrency(ctx, []int{channel.Id})[channel.Id]
			require.NotNil(t, channelSample.Current)
			assert.Equal(t, 2, *channelSample.Current)

			// The independent Key has its own positive pool and limit 1.
			ind, apiErr := AcquireAllocationChannelCapacity(ctx, independent)
			require.Nil(t, apiErr)
			_, apiErr = AcquireAllocationChannelCapacity(ctx, independent)
			require.NotNil(t, apiErr)
			assert.True(t, IsChannelCapacityError(apiErr))

			// Group samples attribute live owners by member entry IDs.
			samples := ReadChannelConcurrencyGroups(ctx, channel.Id, []int64{1}, map[int64][]int64{1: {memberA.EntryID, memberB.EntryID}})
			require.NotNil(t, samples[1].Current)
			assert.Equal(t, 2, *samples[1].Current)
			if backend == "memory" {
				assert.Equal(t, ChannelConcurrencyScopeInstance, samples[1].Scope)
			} else {
				assert.Equal(t, ChannelConcurrencyScopeCluster, samples[1].Scope)
			}

			first.Release()
			// Releasing one member frees exactly one slot: the next admission
			// by the other member succeeds while the group still holds one.
			third, apiErr := AcquireAllocationChannelCapacity(ctx, memberB)
			require.Nil(t, apiErr)
			_, apiErr = AcquireAllocationChannelCapacity(ctx, memberA)
			require.NotNil(t, apiErr)
			third.Release()
			second.Release()
			ind.Release()
			sample := ReadChannelConcurrencyGroups(ctx, channel.Id, []int64{1}, map[int64][]int64{1: {memberA.EntryID, memberB.EntryID}})
			require.NotNil(t, sample[1].Current)
			assert.Equal(t, 0, *sample[1].Current)
		})
	}
}

func TestChannelConcurrencyGroupMembershipTakesEffectOnNextRequest(t *testing.T) {
	require.NoError(t, i18n.Init())
	common.RedisEnabled, common.RDB = false, nil
	channel := newConcurrencyGroupTestChannel(t, 72002, 1, 5)
	ctx := context.Background()
	first, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok)
	second, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok)
	independent, ok := channel.ChannelAllocationByPosition(2)
	require.True(t, ok)
	lease, apiErr := AcquireAllocationChannelCapacity(ctx, first)
	require.Nil(t, apiErr)
	_, apiErr = AcquireAllocationChannelCapacity(ctx, second)
	require.NotNil(t, apiErr, "both members share limit 1")

	// Remove the second Key from the group and give it an independent limit:
	// no drain or restart is involved; its next request resolves a new pool.
	require.NoError(t, model.DB.Model(&model.ChannelKeyEntry{}).Where("id = ?", second.EntryID).Update("max_concurrent_requests", 1).Error)
	updated, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	delete(updated.ChannelInfo.KeyConcurrencyGroups, strconv.FormatInt(second.EntryID, 10))
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", updated.Id).Update("channel_info", updated.ChannelInfo).Error)
	fresh, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	model.InitChannelCache()
	newSecond, ok := fresh.ChannelAllocationByPosition(1)
	require.True(t, ok)
	assert.Equal(t, second.EntryID, newSecond.CapacityPoolID())
	assert.Zero(t, newSecond.ConcurrencyGroupID)

	use, apiErr := AcquireAllocationChannelCapacity(ctx, newSecond)
	require.Nil(t, apiErr)
	_, apiErr = AcquireAllocationChannelCapacity(ctx, independent)
	require.Nil(t, apiErr, "independent Key's limit 5 is untouched")
	// The group member still holds the shared pool.
	_, apiErr = AcquireAllocationChannelCapacity(ctx, first)
	require.NotNil(t, apiErr)
	lease.Release()
	use.Release()
	reacquired, apiErr := AcquireAllocationChannelCapacity(ctx, first)
	require.Nil(t, apiErr)
	reacquired.Release()
}
