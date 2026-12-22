package service

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type channelWaitMoveFaultHook struct {
	before atomic.Bool
}

func (h *channelWaitMoveFaultHook) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return ctx, nil
}

func (*channelWaitMoveFaultHook) AfterProcess(_ context.Context, _ redis.Cmder) error { return nil }

func (h *channelWaitMoveFaultHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	if h.before.CompareAndSwap(true, false) {
		return ctx, errors.New("injected queue move pipeline failure")
	}
	return ctx, nil
}

func (*channelWaitMoveFaultHook) AfterProcessPipeline(context.Context, []redis.Cmder) error {
	return nil
}

func setupChannelWaitLocal(t *testing.T) *channelWaitCoordinator {
	t.Helper()
	require.NoError(t, i18n.Init())
	oldRedis, oldCoordinator := common.RedisEnabled, localChannelWait
	common.RedisEnabled = false
	c := newChannelWaitCoordinator(nil)
	// Drive dispatch explicitly to exercise exact handoff/cancellation order;
	// no scheduler sleeps or performance assertions are needed.
	c.running = true
	localChannelWait = c
	t.Cleanup(func() { common.RedisEnabled, localChannelWait = oldRedis, oldCoordinator })
	return c
}

func channelWaitTestEntry(userID int, candidates ...ChannelWaitCandidate) *channelWaitEntry {
	return &channelWaitEntry{id: uuid.NewString(), userID: userID, ctx: context.Background(), leaseCtx: context.Background(), deadline: time.Now().Add(5 * time.Minute), candidates: candidates, result: make(chan channelWaitResult, 1)}
}

func dispatchChannelWaitTest(c *channelWaitCoordinator) {
	admitReady := true
	if c.client == nil {
		localChannelIdle.Lock()
		defer localChannelIdle.Unlock()
	}
	c.mu.Lock()
	diagnostics := c.dispatchLocked(time.Now(), admitReady)
	c.mu.Unlock()
	logChannelWaitDispatchFailures(diagnostics)
}

// pollChannelWaitTestResult reports a result already delivered to the waiter
// without blocking.
func pollChannelWaitTestResult(entry *channelWaitEntry) (channelWaitResult, bool) {
	select {
	case result := <-entry.result:
		return result, true
	default:
		return channelWaitResult{}, false
	}
}

func TestChannelDiagnosticAdmission(t *testing.T) {
	t.Run("ordinary waiting still requires authentication", func(t *testing.T) {
		setupChannelWaitLocal(t)
		waiter := NewChannelWaiter(t.Context(), 0)
		defer waiter.Close()
		_, apiErr := waiter.Wait(t.Context(), []ChannelWaitCandidate{{ChannelID: 72501}})
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusUnauthorized, apiErr.StatusCode)
	})
	t.Run("background work waits and releases its fixed channel", func(t *testing.T) {
		coordinator := setupChannelWaitLocal(t)
		const channelID = 72502
		settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}
		active, apiErr := AcquireChannelCapacity(t.Context(), channelID, settings)
		require.Nil(t, apiErr)
		defer active.Release()
		admission := NewChannelDiagnosticAdmission(t.Context(), 0)
		defer admission.Close()
		result := make(chan channelWaitResult, 1)
		go func() {
			lease, apiErr := admission.Acquire(t.Context(), channelID, settings)
			result <- channelWaitResult{grant: &ChannelWaitGrant{ChannelID: channelID, Lease: lease}, err: apiErr}
		}()
		select {
		case <-coordinator.wake:
		case <-time.After(3 * time.Second):
			t.Fatal("diagnostic did not enter the queue")
		}
		dispatchChannelWaitTest(coordinator)
		select {
		case <-result:
			t.Fatal("diagnostic bypassed the channel capacity")
		default:
		}
		active.Release()
		dispatchChannelWaitTest(coordinator)
		var admitted channelWaitResult
		select {
		case admitted = <-result:
		case <-time.After(3 * time.Second):
			t.Fatal("released capacity did not admit the diagnostic")
		}
		require.Nil(t, admitted.err)
		require.NotNil(t, admitted.grant.Lease)
		admitted.grant.Lease.Release()
		admitted.grant.Lease.Release()
		localChannelCapacity.Lock()
		remaining := localChannelCapacity.active[channelID]
		localChannelCapacity.Unlock()
		assert.Zero(t, remaining)
		assert.Empty(t, coordinator.entries)
	})
	t.Run("cancellation removes queued background work", func(t *testing.T) {
		coordinator := setupChannelWaitLocal(t)
		const channelID = 72503
		settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}
		active, apiErr := AcquireChannelCapacity(t.Context(), channelID, settings)
		require.Nil(t, apiErr)
		defer active.Release()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		admission := NewChannelDiagnosticAdmission(ctx, 0)
		defer admission.Close()
		result := make(chan *types.NewAPIError, 1)
		go func() {
			lease, apiErr := admission.Acquire(ctx, channelID, settings)
			if lease != nil {
				lease.Release()
			}
			result <- apiErr
		}()
		select {
		case <-coordinator.wake:
		case <-time.After(3 * time.Second):
			t.Fatal("diagnostic did not enter the queue")
		}
		cancel()
		select {
		case apiErr = <-result:
			require.NotNil(t, apiErr)
		case <-time.After(3 * time.Second):
			t.Fatal("queued diagnostic ignored cancellation")
		}
		assert.Empty(t, coordinator.entries)
	})
	t.Run("unsaved preview has no shared capacity owner", func(t *testing.T) {
		setupChannelWaitLocal(t)
		admission := NewChannelDiagnosticAdmission(t.Context(), 0)
		defer admission.Close()
		lease, apiErr := admission.Acquire(t.Context(), 0, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
		require.Nil(t, apiErr)
		require.NotNil(t, lease)
		lease.Release()
		localChannelCapacity.Lock()
		remaining := localChannelCapacity.active[0]
		localChannelCapacity.Unlock()
		assert.Zero(t, remaining)
	})
	t.Run("unlimited admission survives unavailable Redis telemetry", func(t *testing.T) {
		setupChannelWaitLocal(t)
		oldRedis, oldClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, nil
		t.Cleanup(func() { common.RedisEnabled, common.RDB = oldRedis, oldClient })
		admission := NewChannelDiagnosticAdmission(t.Context(), 0)
		defer admission.Close()
		lease, apiErr := admission.Acquire(t.Context(), 72504, dto.ChannelSettings{})
		require.Nil(t, apiErr)
		require.NotNil(t, lease)
		assert.NoError(t, lease.Context().Err())
		assert.Nil(t, lease.Err())
		lease.Release()
		localChannelCapacity.Lock()
		remaining := localChannelCapacity.active[72504]
		localChannelCapacity.Unlock()
		assert.Zero(t, remaining)
	})
}

func TestChannelWaitLocalFIFOAndUnrelatedCandidates(t *testing.T) {
	c := setupChannelWaitLocal(t)
	candidate := ChannelWaitCandidate{ChannelID: 72101, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	active, apiErr := AcquireChannelCapacity(context.Background(), candidate.ChannelID, candidate.Settings)
	require.Nil(t, apiErr)
	defer active.Release()
	first := channelWaitTestEntry(1, candidate)
	second := channelWaitTestEntry(2, candidate)
	unrelated := channelWaitTestEntry(3, ChannelWaitCandidate{ChannelID: 72102, Settings: candidate.Settings})
	for _, entry := range []*channelWaitEntry{first, second, unrelated} {
		require.Nil(t, c.register(entry, 1000, 20))
	}
	dispatchChannelWaitTest(c)
	select {
	case <-first.result:
		t.Fatal("full channel granted before release")
	default:
	}
	other := <-unrelated.result
	require.NotNil(t, other.grant)
	other.grant.Lease.Release()
	active.Release()
	_, apiErr = AcquireChannelCapacity(context.Background(), candidate.ChannelID, candidate.Settings)
	require.NotNil(t, apiErr, "a newcomer cannot steal the released queued slot")
	dispatchChannelWaitTest(c)
	firstGrant := <-first.result
	require.NotNil(t, firstGrant.grant)
	select {
	case <-second.result:
		t.Fatal("second waiter overtook active first waiter")
	default:
	}
	firstGrant.grant.Lease.Release()
	dispatchChannelWaitTest(c)
	secondGrant := <-second.result
	require.NotNil(t, secondGrant.grant)
	secondGrant.grant.Lease.Release()
	assert.Empty(t, c.entries)
	localChannelCapacity.Lock()
	assert.Zero(t, localChannelCapacity.active[candidate.ChannelID])
	localChannelCapacity.Unlock()
}

func TestChannelWaitRegistrationRechecksReleasedCapacityAndKeepsRequestAlive(t *testing.T) {
	c := setupChannelWaitLocal(t)
	candidate := ChannelWaitCandidate{ChannelID: 72103, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	active, apiErr := AcquireChannelCapacity(context.Background(), candidate.ChannelID, candidate.Settings)
	require.Nil(t, apiErr)
	_, apiErr = AcquireChannelCapacity(context.Background(), candidate.ChannelID, candidate.Settings)
	require.NotNil(t, apiErr)
	active.Release() // release happened before registration: no lost wakeup
	<-c.wake
	requestDeadline := time.Now().Add(time.Minute)
	requestCtx, cancelRequest := context.WithDeadline(context.Background(), requestDeadline)
	defer cancelRequest()
	waiter := NewChannelWaiter(requestCtx, 1)
	defer waiter.Close()
	result := make(chan channelWaitResult, 1)
	go func() {
		grant, err := waiter.Wait(requestCtx, []ChannelWaitCandidate{candidate})
		result <- channelWaitResult{grant: grant, err: err}
	}()
	<-c.wake // registration completed and schedules an immediate recheck
	c.mu.Lock()
	registeredDeadline := c.entries[0].deadline
	c.mu.Unlock()
	assert.Equal(t, requestDeadline, registeredDeadline, "abandoned queue tickets must expire when the request deadline ends")
	dispatchChannelWaitTest(c)
	got := <-result
	require.Nil(t, got.err)
	require.NotNil(t, got.grant)
	assert.NoError(t, got.grant.Lease.Context().Err(), "ending the parking context must not cancel the admitted upstream")
	got.grant.Lease.Release()
}

func TestChannelWaitBoundsCancellationAndFixedDeadline(t *testing.T) {
	c := setupChannelWaitLocal(t)
	candidate := ChannelWaitCandidate{ChannelID: 72104, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	first := channelWaitTestEntry(1, candidate)
	second := channelWaitTestEntry(2, candidate)
	require.Nil(t, c.register(first, 2, 1))
	assert.Equal(t, types.ErrorCodeChannelCapacityQueueFull, c.register(channelWaitTestEntry(1, candidate), 2, 1).GetErrorCode())
	require.Nil(t, c.register(second, 2, 1))
	assert.Equal(t, types.ErrorCodeChannelCapacityQueueFull, c.register(channelWaitTestEntry(3, candidate), 2, 1).GetErrorCode())
	c.remove(first)
	c.remove(first)
	c.remove(second)

	ctx, cancel := context.WithCancel(context.Background())
	entry := channelWaitTestEntry(1, candidate)
	entry.ctx = ctx
	require.Nil(t, c.register(entry, 2, 1))
	cancel()
	dispatchChannelWaitTest(c)
	got := <-entry.result
	require.Nil(t, got.grant)
	require.NotNil(t, got.err)
	assert.Empty(t, c.entries)

	waiter := NewChannelWaiter(context.Background(), 1)
	defer waiter.Close()
	waiter.deadline = time.Now().Add(-time.Second)
	for range 2 {
		grant, err := waiter.Wait(context.Background(), []ChannelWaitCandidate{candidate})
		assert.Nil(t, grant)
		require.NotNil(t, err)
		assert.Equal(t, types.ErrorCodeChannelCapacityWaitTimeout, err.GetErrorCode())
	}
	closed := NewChannelWaiter(context.Background(), 1)
	closed.Close()
	closed.Close()
	grant, err := closed.Wait(context.Background(), []ChannelWaitCandidate{candidate})
	assert.Nil(t, grant)
	require.NotNil(t, err)
	assert.Empty(t, c.entries)
	unauthenticated := NewChannelWaiter(context.Background(), 0)
	defer unauthenticated.Close()
	grant, apiErr := unauthenticated.Wait(context.Background(), []ChannelWaitCandidate{candidate})
	assert.Nil(t, grant)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusUnauthorized, apiErr.StatusCode)
}

func TestChannelWaitUpstreamBusyAllowsOnlyOneProbeAndHonorsBackoff(t *testing.T) {
	c := setupChannelWaitLocal(t)
	candidate := ChannelWaitCandidate{ChannelID: 72105}
	require.Nil(t, ReportChannelUpstreamBusy(context.Background(), candidate.ChannelID, 45*time.Second))
	first, second := channelWaitTestEntry(1, candidate), channelWaitTestEntry(2, candidate)
	require.Nil(t, c.register(first, 1000, 20))
	require.Nil(t, c.register(second, 1000, 20))
	dispatchChannelWaitTest(c)
	select {
	case <-first.result:
		t.Fatal("busy Retry-After was ignored")
	default:
	}
	c.mu.Lock()
	c.busy[candidate.ChannelID].until = time.Time{}
	c.mu.Unlock()
	dispatchChannelWaitTest(c)
	grant := <-first.result
	require.NotNil(t, grant.grant)
	select {
	case <-second.result:
		t.Fatal("more than one upstream probe granted")
	default:
	}
	require.Nil(t, ReportChannelUpstreamBusy(context.Background(), candidate.ChannelID, time.Minute))
	grant.grant.Lease.Release()
	dispatchChannelWaitTest(c)
	select {
	case <-second.result:
		t.Fatal("release bypassed the renewed upstream backoff")
	default:
	}
	c.mu.Lock()
	c.busy[candidate.ChannelID].until = time.Time{}
	c.mu.Unlock()
	dispatchChannelWaitTest(c)
	grant = <-second.result
	require.NotNil(t, grant.grant)
	grant.grant.Lease.MarkUpstreamAvailable()
	grant.grant.Lease.Release()
	assert.Empty(t, c.busy)
}

func TestChannelWaitRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"15", 15 * time.Second}, {"99999999", time.Minute}, {"-1", 0}, {"invalid", 0},
		{now.Add(30 * time.Second).Format(http.TimeFormat), 30 * time.Second},
	} {
		t.Run(tc.value, func(t *testing.T) { assert.Equal(t, tc.want, ParseChannelRetryAfter(tc.value, now)) })
	}
}

func TestChannelWaitCancellationAfterGrantReturnsSlot(t *testing.T) {
	c := setupChannelWaitLocal(t)
	candidate := ChannelWaitCandidate{ChannelID: 72106, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	ctx, cancel := context.WithCancel(context.Background())
	waiter := NewChannelWaiter(ctx, 1)
	defer waiter.Close()
	result := make(chan channelWaitResult, 1)
	go func() {
		grant, apiErr := waiter.Wait(ctx, []ChannelWaitCandidate{candidate})
		result <- channelWaitResult{grant: grant, err: apiErr}
	}()
	<-c.wake
	localChannelIdle.Lock()
	c.mu.Lock()
	require.Len(t, c.entries, 1)
	entry := c.entries[0]
	grant := c.tryLocal(entry, candidate, time.Now())
	require.NotNil(t, grant)
	// Cancellation and grant become observable together. Wait must return
	// the raced reservation regardless of which select branch runs first.
	cancel()
	c.entries = nil
	entry.result <- channelWaitResult{grant: grant}
	c.mu.Unlock()
	localChannelIdle.Unlock()
	got := <-result
	assert.Nil(t, got.grant)
	require.NotNil(t, got.err)
	replacement, apiErr := AcquireChannelCapacity(context.Background(), candidate.ChannelID, candidate.Settings)
	require.Nil(t, apiErr)
	replacement.Release()
}

// A Key can be removed or reconfigured while it is still parked. Dropping
// only the removed identity, or refreshing a revised one, must not take the
// shared pool's surviving Key down with it: the sibling behind it is admitted
// in the same sweep and the removed ticket ends without a grant.
func TestChannelWaitDropsReconfiguredKeyCandidateFromSharedPool(t *testing.T) {
	t.Setenv("CHANNEL_CAPACITY_ENFORCEMENT", "on")
	for _, tc := range []struct {
		name   string
		remove bool
	}{
		{name: "removed Key drops and admits sibling", remove: true},
		{name: "revised Key refreshes and keeps waiting", remove: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			coordinator := setupChannelWaitLocal(t)
			database := model.DB
			require.NoError(t, database.AutoMigrate(&model.ChannelKeyEntry{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{}, &model.Ability{}, &model.Option{}))
			channel := &model.Channel{
				Name: t.Name(), Type: constant.ChannelTypeOpenAI,
				Key: "sk-wait-deleted\nsk-wait-survivor", Models: "model-a", Group: "default", Status: common.ChannelStatusEnabled,
				ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
			}
			channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
			require.NoError(t, channel.Insert())
			channelID := channel.Id
			t.Cleanup(func() {
				require.NoError(t, FlushChannelCapacityDrains(context.Background()))
				channelPoolPolicies.Lock()
				delete(channelPoolPolicies.entries, channelID)
				channelPoolPolicies.Unlock()
				for _, row := range []any{&model.ChannelCapacityParticipant{}, &model.ChannelCapacityPolicy{}, &model.ChannelKeyEntry{}, &model.Ability{}} {
					require.NoError(t, model.DB.Where("channel_id = ?", channelID).Delete(row).Error)
				}
				require.NoError(t, model.DB.Delete(&model.Channel{}, channelID).Error)
			})
			stale, ok := channel.ChannelAllocationByPosition(0)
			require.True(t, ok)
			survivor, ok := channel.ChannelAllocationByPosition(1)
			require.True(t, ok)
			require.Nil(t, stale.MaxConcurrentRequests)
			require.Nil(t, survivor.MaxConcurrentRequests, "both Keys inherit one shared channel pool")

			updated, err := model.UpdateChannelKeyAllocations(channelID, channel.ChannelInfo.KeyEntryRevision, func(entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
				if tc.remove {
					return entries[1:], entries[:1], nil
				}
				entries[0].Status = common.ChannelStatusManuallyDisabled
				entries[0].ConfigRevision++
				return entries, nil, nil
			})
			require.NoError(t, err)
			refreshed, ok := updated.ChannelAllocationByPosition(0)
			require.True(t, ok)
			if tc.remove {
				survivor, ok = updated.ChannelAllocationByPosition(0)
				require.True(t, ok)
				require.Equal(t, channel.KeyEntryIDs[1], survivor.EntryID, "the survivor keeps its stable identity")
			} else {
				assert.Equal(t, stale.EntryID, refreshed.EntryID, "a revision keeps the stable identity")
				assert.Equal(t, updated.KeyEntryRevisions[0], refreshed.Revision, "the revision moved")
				survivor, ok = updated.ChannelAllocationByPosition(1)
				require.True(t, ok)
			}

			parked := channelWaitTestEntry(1, ChannelWaitCandidate{ChannelID: channelID, Allocation: stale})
			defer coordinator.remove(parked)
			// Hold the shared pool before parking so the sweep exercises the
			// revision refresh without granting anything.
			held, apiErr := AcquireAllocationChannelCapacity(t.Context(), survivor)
			defer held.Release()
			require.Nil(t, apiErr)
			require.Nil(t, coordinator.register(parked, 10, 10))
			dispatchChannelWaitTest(coordinator)
			if tc.remove {
				select {
				case result := <-parked.result:
					if result.grant != nil {
						defer result.grant.Lease.Release()
					}
					require.Nil(t, result.grant)
					require.NotNil(t, result.err)
					assert.Equal(t, types.ErrorCodeChannelKeyScopeUnsatisfied, result.err.GetErrorCode())
				default:
					require.FailNow(t, "a fully deleted candidate set must end instead of parking")
				}
				assert.Empty(t, coordinator.entries)
				held.Release()
				sibling := channelWaitTestEntry(2, ChannelWaitCandidate{ChannelID: channelID, Allocation: survivor})
				defer coordinator.remove(sibling)
				require.Nil(t, coordinator.register(sibling, 10, 10))
				dispatchChannelWaitTest(coordinator)
				var admitted channelWaitResult
				select {
				case admitted = <-sibling.result:
				default:
					require.FailNow(t, "the surviving sibling still waited behind the removed Key")
				}
				if admitted.grant != nil {
					defer admitted.grant.Lease.Release()
				}
				require.Nil(t, admitted.err)
				require.NotNil(t, admitted.grant)
				assert.Equal(t, survivor.EntryID, admitted.grant.Allocation.EntryID)
				admitted.grant.Lease.Release()
			} else {
				select {
				case result := <-parked.result:
					if result.grant != nil {
						defer result.grant.Lease.Release()
					}
					require.FailNow(t, "a revised Key must stay queued while its pool is busy, got %+v", result)
				default:
				}
				require.Len(t, coordinator.entries, 1)
				assert.Equal(t, stale.EntryID, coordinator.entries[0].candidates[0].Allocation.EntryID)
				assert.Equal(t, refreshed.Revision, coordinator.entries[0].candidates[0].Allocation.Revision, "the parked ticket holds the refreshed revision")
				held.Release()
				dispatchChannelWaitTest(coordinator)
				var admitted channelWaitResult
				select {
				case admitted = <-parked.result:
				default:
					require.FailNow(t, "the revised Key was not admitted after the pool freed")
				}
				if admitted.grant != nil {
					defer admitted.grant.Lease.Release()
				}
				require.Nil(t, admitted.err)
				require.NotNil(t, admitted.grant)
				assert.Equal(t, refreshed.EntryID, admitted.grant.Allocation.EntryID)
				assert.Equal(t, refreshed.Revision, admitted.grant.Allocation.Revision)
				admitted.grant.Lease.Release()
			}
			assert.Empty(t, coordinator.entries)
			localChannelPools.Lock()
			assert.Zero(t, localChannelPools.active[channelCapacityPool{channelID: channelID}], "the stale Key leaks no shared slot")
			localChannelPools.Unlock()
			replacement, apiErr := AcquireAllocationChannelCapacity(t.Context(), survivor)
			defer replacement.Release()
			require.Nil(t, apiErr, "a newcomer is not refused by the stale Key's ghost waiter")
			replacement.Release()
		})
	}
}

func TestChannelWaitRedis(t *testing.T) {
	address := os.Getenv("TEST_REDIS_ADDR")
	if address == "" {
		t.Skip("TEST_REDIS_ADDR is required for real Redis queue verification")
	}
	require.NoError(t, i18n.Init())
	client := redis.NewClient(&redis.Options{Addr: address})
	peer := redis.NewClient(&redis.Options{Addr: address})
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	ctx := context.Background()
	require.NoError(t, client.Ping(ctx).Err())
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() { common.RedisEnabled, common.RDB = oldRedis, oldClient })
	c1, c2 := newChannelWaitCoordinator(client), newChannelWaitCoordinator(peer)
	c1.running, c2.running = true, true
	id := int(time.Now().UnixNano())
	candidate := ChannelWaitCandidate{ChannelID: id, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	t.Cleanup(func() {
		_ = client.Del(ctx, channelWaitGlobalKey, channelWaitUserKey(0), channelWaitUserKey(id), channelWaitUserKey(id+1), channelWaitQueueKey(id), channelWaitBusyKey(id), channelCapacityKey(id)).Err()
	})
	first, second := channelWaitTestEntry(id, candidate), channelWaitTestEntry(id+1, candidate)
	active, apiErr := acquireRedisChannelCapacity(ctx, client, id, 1)
	require.Nil(t, apiErr)
	defer active.Release()
	require.Nil(t, c1.register(first, 2, 1))
	require.Nil(t, c2.register(second, 2, 1))
	assert.Equal(t, types.ErrorCodeChannelCapacityQueueFull, c2.register(channelWaitTestEntry(id+1, candidate), 2, 1).GetErrorCode())
	active.Release()
	_, apiErr = acquireRedisChannelCapacity(ctx, peer, id, 1)
	require.NotNil(t, apiErr, "newcomer must not bypass cluster queue")
	dispatchChannelWaitTest(c2)
	select {
	case <-second.result:
		t.Fatal("second instance overtook older ticket")
	default:
	}
	dispatchChannelWaitTest(c1)
	grant := <-first.result
	require.NotNil(t, grant.grant)
	grant.grant.Lease.Release()
	dispatchChannelWaitTest(c2)
	grant = <-second.result
	require.NotNil(t, grant.grant)
	grant.grant.Lease.Release()
	assert.Zero(t, client.ZCard(ctx, channelWaitGlobalKey).Val())
	assert.Zero(t, client.ZCard(ctx, channelCapacityKey(id)).Val())

	// An abandoned ticket is expired using Redis time, without sleeping. A
	// recovery sweep must progress even if no PubSub notification was received.
	stale, current := channelWaitTestEntry(id, candidate), channelWaitTestEntry(id+1, candidate)
	require.Nil(t, c1.register(stale, 2, 1))
	require.Nil(t, c2.register(current, 2, 1))
	clock, err := client.Time(ctx).Result()
	require.NoError(t, err)
	require.NoError(t, client.ZAdd(ctx, channelWaitGlobalKey, &redis.Z{Score: float64(clock.Add(-time.Second).UnixMilli()), Member: stale.id}).Err())
	dispatchChannelWaitTest(c2)
	grant = <-current.result
	require.NotNil(t, grant.grant)
	grant.grant.Lease.Release()
	c1.remove(stale)
	assert.Zero(t, client.ZCard(ctx, channelWaitQueueKey(id)).Val())

	// An unlimited upstream rejection still permits only one cluster probe.
	require.Nil(t, ReportChannelUpstreamBusy(ctx, id, time.Minute))
	first, second = channelWaitTestEntry(id, ChannelWaitCandidate{ChannelID: id}), channelWaitTestEntry(id+1, ChannelWaitCandidate{ChannelID: id})
	require.Nil(t, c1.register(first, 2, 1))
	require.Nil(t, c2.register(second, 2, 1))
	dispatchChannelWaitTest(c1)
	select {
	case <-first.result:
		t.Fatal("Redis ignored upstream backoff")
	default:
	}
	require.NoError(t, client.HSet(ctx, channelWaitBusyKey(id), "until", 0).Err())
	// A gate created by an old rejection may be close to expiry when capacity
	// becomes available. The new probe must retain ownership until renewal.
	require.NoError(t, client.PExpire(ctx, channelWaitBusyKey(id), channelCapacityLeaseTTL/6).Err())
	dispatchChannelWaitTest(c1)
	grant = <-first.result
	require.NotNil(t, grant.grant)
	probeTTL, err := client.PTTL(ctx, channelWaitBusyKey(id)).Result()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, probeTTL, channelCapacityLeaseTTL, "admission must preserve the probe gate through its first renewal")
	dispatchChannelWaitTest(c2)
	select {
	case <-second.result:
		t.Fatal("multiple Redis upstream probes admitted")
	default:
	}
	require.True(t, grant.grant.Lease.renew())
	grant.grant.Lease.MarkUpstreamAvailable()
	grant.grant.Lease.Release()
	dispatchChannelWaitTest(c2)
	grant = <-second.result
	require.NotNil(t, grant.grant)
	grant.grant.Lease.Release()
	assert.Zero(t, client.Exists(ctx, channelWaitBusyKey(id)).Val())
	assert.Zero(t, client.ZCard(ctx, channelCapacityKey(id)).Val())

	t.Run("internal diagnostics cancel and release Redis ownership", func(t *testing.T) {
		coordinator := newChannelWaitCoordinator(client)
		coordinator.running = true
		active, apiErr := acquireRedisChannelCapacity(ctx, client, id, 1)
		require.Nil(t, apiErr)
		defer active.Release()
		requestCtx, cancel := context.WithCancel(t.Context())
		defer cancel()
		admission := NewChannelDiagnosticAdmission(requestCtx, 0)
		admission.waiter.coordinator = coordinator
		defer admission.Close()
		result := make(chan channelWaitResult, 1)
		go func() {
			lease, apiErr := admission.Acquire(requestCtx, id, candidate.Settings)
			result <- channelWaitResult{grant: &ChannelWaitGrant{Lease: lease}, err: apiErr}
		}()
		select {
		case <-coordinator.wake:
		case <-time.After(3 * time.Second):
			t.Fatal("internal diagnostic did not enter Redis queue")
		}
		assert.EqualValues(t, 1, client.ZCard(ctx, channelWaitUserKey(0)).Val())
		cancel()
		select {
		case canceled := <-result:
			require.NotNil(t, canceled.err)
			assert.Nil(t, canceled.grant.Lease)
		case <-time.After(3 * time.Second):
			t.Fatal("internal Redis diagnostic ignored cancellation")
		}
		assert.Zero(t, client.ZCard(ctx, channelWaitUserKey(0)).Val())
		assert.Zero(t, client.ZCard(ctx, channelWaitQueueKey(id)).Val())
		assert.EqualValues(t, 1, client.ZCard(ctx, channelCapacityKey(id)).Val())

		// Use a fresh deterministic dispatcher for the next request; cancellation
		// notifications from the prior request cannot stand in for registration.
		coordinator = newChannelWaitCoordinator(client)
		coordinator.running = true
		next := NewChannelDiagnosticAdmission(t.Context(), 0)
		next.waiter.coordinator = coordinator
		defer next.Close()
		go func() {
			lease, apiErr := next.Acquire(t.Context(), id, candidate.Settings)
			result <- channelWaitResult{grant: &ChannelWaitGrant{Lease: lease}, err: apiErr}
		}()
		select {
		case <-coordinator.wake:
		case <-time.After(3 * time.Second):
			t.Fatal("replacement internal diagnostic did not queue")
		}
		active.Release()
		dispatchChannelWaitTest(coordinator)
		select {
		case admitted := <-result:
			require.Nil(t, admitted.err)
			require.NotNil(t, admitted.grant.Lease)
			admitted.grant.Lease.Release()
			admitted.grant.Lease.Release()
		case <-time.After(3 * time.Second):
			t.Fatal("replacement internal diagnostic was not admitted")
		}
		assert.Zero(t, client.ZCard(ctx, channelWaitGlobalKey).Val())
		assert.Zero(t, client.ZCard(ctx, channelWaitUserKey(0)).Val())
		assert.Zero(t, client.ZCard(ctx, channelWaitQueueKey(id)).Val())
		assert.Zero(t, client.ZCard(ctx, channelCapacityKey(id)).Val())
	})

	// Coordination failure is unavailable, never a falsely full channel or
	// an independent local admission. Close only the dedicated test peer.
	require.NoError(t, peer.Close())
	apiErr = c2.register(channelWaitTestEntry(id, candidate), 2, 1)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, apiErr.GetErrorCode())
}

func TestChannelWaitPoolMoveRetainsAndRetriesQueueMembership(t *testing.T) {
	for _, mode := range []string{"command-failure", "lost-reply-before-commit", "lost-reply-after-commit"} {
		t.Run(mode, func(t *testing.T) {
			server := miniredis.RunT(t)
			client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			t.Cleanup(func() { _ = client.Close() })
			ctx := t.Context()
			now := time.Now().UTC().Truncate(time.Second)
			server.SetTime(now)

			const userID = 77101
			const ticketID = "queued-ticket-move"
			const oldQueue = "new-api:channel-wait:pool:77101:41"
			allocation := model.ChannelAllocation{EntryID: 42, MaxConcurrentRequests: common.GetPointer(1)}
			candidate := ChannelWaitCandidate{Allocation: allocation}
			newQueue := candidate.queueKey()
			entry := &channelWaitEntry{
				id: ticketID, userID: userID, ctx: context.Background(), leaseCtx: context.Background(),
				deadline: now.Add(time.Minute), sequence: 7, candidates: []ChannelWaitCandidate{candidate},
				result: make(chan channelWaitResult, 1), candidateOffset: 0,
				candidateQueues: []string{oldQueue}, redisQueues: []string{oldQueue},
			}
			globalExpiry := float64(now.Add(channelWaitTicketLeaseTTL).UnixMilli())
			for key, score := range map[string]float64{
				channelWaitGlobalKey:       globalExpiry,
				channelWaitUserKey(userID): globalExpiry,
				oldQueue:                   7,
			} {
				require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: score, Member: ticketID}).Err())
			}

			coordinator := newChannelWaitCoordinator(client)
			coordinator.entries = []*channelWaitEntry{entry}
			fault := &channelWaitMoveFaultHook{}
			client.AddHook(fault)
			pipe := client.Pipeline()
			attempt := coordinator.prepareRedisPoolWait(entry, pipe, context.Background())
			require.NotNil(t, attempt)
			require.NotNil(t, attempt.move)
			switch mode {
			case "command-failure":
				fault.before.Store(true)
				_, err := pipe.Exec(ctx)
				require.Error(t, err)
			case "lost-reply-before-commit":
				attempt.move.SetErr(errors.New("queue move reply lost before commit"))
			case "lost-reply-after-commit":
				_, err := pipe.Exec(ctx)
				require.NoError(t, err)
				attempt.move.SetErr(errors.New("queue move reply lost after commit"))
			}
			grant, apiErr := coordinator.finishRedisPoolWait(entry, attempt)
			assert.Nil(t, grant)
			assert.Nil(t, apiErr, "failed or ambiguous move remains queued for retry")
			assert.ElementsMatch(t, []string{oldQueue, newQueue}, entry.redisQueues, "do not forget either possible Redis membership")
			assert.Contains(t, channelWaitEntryKeys(entry), oldQueue, "renewal and cancellation retain the old key")
			assert.Contains(t, channelWaitEntryKeys(entry), newQueue, "renewal and cancellation cover the new key")

			server.SetTime(now.Add(time.Second))
			coordinator.renewTickets()
			ticketScore, err := client.ZScore(ctx, channelWaitGlobalKey, ticketID).Result()
			require.NoError(t, err, "a still-live ticket renews while migration is pending")
			assert.Greater(t, ticketScore, globalExpiry)

			pipe = client.Pipeline()
			retry := coordinator.prepareRedisPoolWait(entry, pipe, context.Background())
			require.NotNil(t, retry)
			require.NotNil(t, retry.move)
			_, err = pipe.Exec(ctx)
			require.NoError(t, err)
			grant, apiErr = coordinator.finishRedisPoolWait(entry, retry)
			assert.Nil(t, grant)
			assert.Nil(t, apiErr)
			assert.Equal(t, []string{newQueue}, entry.redisQueues, "confirmed retry publishes the desired queue set")
			_, err = client.ZScore(ctx, oldQueue, ticketID).Result()
			assert.ErrorIs(t, err, redis.Nil, "confirmed migration removes the old candidate record")
			_, err = client.ZScore(ctx, newQueue, ticketID).Result()
			require.NoError(t, err, "confirmed migration creates the new candidate record")

			require.NoError(t, channelWaitRemoveScript.Run(ctx, client, channelWaitEntryKeys(entry), ticketID, channelWaitNotifications).Err())
			_, err = client.ZScore(ctx, newQueue, ticketID).Result()
			assert.ErrorIs(t, err, redis.Nil, "terminal cleanup removes the acknowledged new membership")
		})
	}
}

func TestChannelWaitRedisShortLeaseExpiresDeadHeadAndRenewsLiveWaiter(t *testing.T) {
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	now := time.Now().UTC().Truncate(time.Second)
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })

	oldRedis, oldClient, oldLeaseTTL := common.RedisEnabled, common.RDB, channelWaitTicketLeaseTTL
	common.RedisEnabled, common.RDB = true, client
	channelWaitTicketLeaseTTL = 2 * time.Second
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB, channelWaitTicketLeaseTTL = oldRedis, oldClient, oldLeaseTTL
	})

	id := 72601
	candidate := ChannelWaitCandidate{ChannelID: id, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	ctx := context.Background()

	// Dead gateway registers a ticket with a 5-minute deadline; Redis must cap
	// its member score at the short heartbeat lease (2s), not 5 minutes.
	deadCoord := newChannelWaitCoordinator(client)
	deadCoord.running = true
	deadEntry := channelWaitTestEntry(11, candidate)
	require.Nil(t, deadCoord.register(deadEntry, 10, 10))
	t.Cleanup(func() { deadCoord.remove(deadEntry) })

	deadScore, err := client.ZScore(ctx, channelWaitGlobalKey, deadEntry.id).Result()
	require.NoError(t, err)
	assert.LessOrEqual(t, deadScore, float64(now.Add(channelWaitTicketLeaseTTL+time.Second).UnixMilli()),
		"initial Redis ticket expiry must be bounded by the short heartbeat lease, not the full 5m deadline")

	// A healthy peer queues behind the dead head alongside a second entry whose
	// deadline is near expiry. Renewing must extend the healthy peer without
	// shrinking its lease to the near-expiry entry's remaining window.
	liveCoord := newChannelWaitCoordinator(client)
	liveCoord.running = true
	liveEntry := channelWaitTestEntry(12, candidate)
	nearExpiry := channelWaitTestEntry(13, ChannelWaitCandidate{ChannelID: id + 1, Settings: candidate.Settings})
	nearExpiry.deadline = time.Now().Add(150 * time.Millisecond)
	require.Nil(t, liveCoord.register(liveEntry, 10, 10))
	require.Nil(t, liveCoord.register(nearExpiry, 10, 10))
	t.Cleanup(func() { liveCoord.remove(liveEntry); liveCoord.remove(nearExpiry) })

	// Advance 1s and renew ONLY liveCoord (simulating deadCoord crashed/SIGKILLed).
	server.SetTime(now.Add(time.Second))
	liveCoord.renewTickets()

	liveScore, err := client.ZScore(ctx, channelWaitGlobalKey, liveEntry.id).Result()
	require.NoError(t, err)
	assert.Greater(t, liveScore, deadScore, "live waiter lease must be renewed past the dead head's expiry")
	assert.GreaterOrEqual(t, liveScore, float64(now.Add(2500*time.Millisecond).UnixMilli()),
		"a near-expiry sibling must not shrink another live waiter's renewed lease")

	// Advance past deadEntry's 2s short lease (while still well inside 5m):
	// deadEntry expires automatically and liveEntry immediately takes the slot.
	server.SetTime(now.Add(2500 * time.Millisecond))
	dispatchChannelWaitTest(liveCoord)
	select {
	case result := <-liveEntry.result:
		require.Nil(t, result.err)
		require.NotNil(t, result.grant)
		result.grant.Lease.Release()
	case <-time.After(3 * time.Second):
		t.Fatal("live waiter behind a dead head was not promoted after the short lease expired")
	}

	// Renewing an already-expired dead ticket must never revive it.
	deadCoord.renewTickets()
	stillDeadScore, err := client.ZScore(ctx, channelWaitGlobalKey, deadEntry.id).Result()
	if err == nil {
		assert.LessOrEqual(t, stillDeadScore, float64(now.Add(2500*time.Millisecond).UnixMilli()),
			"expired ticket must never be revived by renewal")
	}
}

func TestShutdownChannelWaitersReleasesLocalQueueAndNotifiesWaiters(t *testing.T) {
	c := setupChannelWaitLocal(t)
	candidate := ChannelWaitCandidate{ChannelID: 72602, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	active, apiErr := AcquireChannelCapacity(t.Context(), candidate.ChannelID, candidate.Settings)
	require.Nil(t, apiErr)
	defer active.Release()
	entry := channelWaitTestEntry(9, candidate)
	waitCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entry.ctx = waitCtx
	entry.cancel = cancel
	require.Nil(t, c.register(entry, 10, 10))
	ShutdownChannelWaiters(context.Background())
	select {
	case result := <-entry.result:
		require.Nil(t, result.grant)
		require.NotNil(t, result.err)
		assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, result.err.GetErrorCode())
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not wake a queued waiter")
	}
	assert.Empty(t, c.entries, "shutdown removes every local queued ticket")
}

func TestShutdownChannelWaitersRemovesRedisTicketsAndUnblocksPeers(t *testing.T) {
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	server.SetTime(time.Now().UTC().Truncate(time.Second))
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })

	oldRedis, oldClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() { common.RedisEnabled, common.RDB = oldRedis, oldClient })

	id := 72603
	candidate := ChannelWaitCandidate{ChannelID: id, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	c := newChannelWaitCoordinator(client)
	c.running = true
	entry := channelWaitTestEntry(11, candidate)
	require.Nil(t, c.register(entry, 10, 10))

	ShutdownChannelWaiters(context.Background())
	ctx := context.Background()
	assert.Zero(t, client.ZCard(ctx, channelWaitGlobalKey).Val())
	assert.Zero(t, client.ZCard(ctx, channelWaitUserKey(11)).Val())
	assert.Zero(t, client.ZCard(ctx, candidate.queueKey()).Val())
	assert.Empty(t, c.entries)
}

// channelPoolGrantFaultHook injects the two failures this test set covers: a
// pool admission acknowledgement lost after the script committed, and a
// transient cleanup failure while Redis is reachable.
type channelPoolGrantFaultHook struct {
	lostReply   atomic.Bool
	failCleanup atomic.Bool
	failBefore  atomic.Bool
}

func (h *channelPoolGrantFaultHook) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return ctx, nil
}

// AfterProcess sees single-command cleanup traffic (eval/evalsha/del/zrem)
// while the lost admission reply is injected on the admission pipeline only.
func (h *channelPoolGrantFaultHook) AfterProcess(_ context.Context, cmd redis.Cmder) error {
	if h.failCleanup.Load() {
		switch cmd.Name() {
		case "eval", "evalsha", "del", "zrem":
			return errors.New("injected transient cleanup failure")
		}
	}
	return nil
}

func (h *channelPoolGrantFaultHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	if h.failBefore.CompareAndSwap(true, false) {
		return ctx, errors.New("injected pre-commit pool admission failure")
	}
	return ctx, nil
}

func (h *channelPoolGrantFaultHook) AfterProcessPipeline(_ context.Context, cmds []redis.Cmder) error {
	if !h.lostReply.CompareAndSwap(true, false) {
		return nil
	}
	for _, cmd := range cmds {
		if cmd.Name() != "eval" && cmd.Name() != "evalsha" {
			continue
		}
		for _, arg := range cmd.Args() {
			if script, ok := arg.(string); ok && strings.Contains(script, "KEYS[3],'owner','index','probe'") {
				cmd.SetErr(errors.New("injected lost pool admission reply"))
				return nil
			}
		}
	}
	return nil
}

func channelPoolWaitFixture(t *testing.T) (*redis.Client, int, model.Channel) {
	t.Helper()
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	now := time.Now().UTC().Truncate(time.Second)
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })

	database, err := gorm.Open(sqlite.Open(t.TempDir()+"/pool-grant.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	connection, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, connection.Close()) })

	oldDB, oldType := model.DB, common.MainDatabaseType()
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.RedisEnabled, common.RDB = true, client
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
	const channelID = 78001
	channel := model.Channel{Id: channelID, Key: "shared\nindependent", Models: "m", Group: "default", Status: common.ChannelStatusEnabled, ChannelInfo: model.ChannelInfo{IsMultiKey: true}}
	channel.SetSetting(dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(2)})
	require.NoError(t, channel.Insert())
	t.Cleanup(func() {
		for _, row := range []any{&model.ChannelCapacityParticipant{}, &model.ChannelCapacityPolicy{}, &model.ChannelKeyEntry{}, &model.Ability{}} {
			require.NoError(t, database.Where("channel_id = ?", channel.Id).Delete(row).Error)
		}
		require.NoError(t, database.Delete(&model.Channel{}, channel.Id).Error)
	})
	require.NoError(t, database.Model(&model.ChannelKeyEntry{}).Where("id = ?", channel.KeyEntryIDs[1]).Update("max_concurrent_requests", 2).Error)
	require.NoError(t, database.First(&channel, channel.Id).Error)
	return client, channelID, channel
}

// TestChannelWaitPoolGrantLostReplyRetriesExactCleanup proves an ambiguous pool
// admission keeps the exact identities it wrote (shared pool 0 included), a
// transient cleanup failure is retried, and healthy holders in the same pool
// are untouched.
func TestChannelWaitPoolGrantLostReplyRetriesExactCleanup(t *testing.T) {
	client, channelID, channel := channelPoolWaitFixture(t)
	ctx := t.Context()

	shared, ok := channel.ChannelAllocationByPosition(0)
	require.True(t, ok, "entry 42 inherits the shared channel pool")
	require.Nil(t, shared.MaxConcurrentRequests)
	independent, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok, "entry 43 has its own pool")
	require.NotNil(t, independent.MaxConcurrentRequests)

	totalKey := channelCapacityKey(channelID)
	sharedPoolKey := channelCapacityPoolKey(channelID, 0)
	independentPoolKey := channelCapacityPoolKey(channelID, 43)

	// go-redis stores hooks in a plain slice read by every command, so
	// AddHook must run once before any dispatch starts a cleanup worker.
	// Both subtests then toggle only this hook's atomic fault flags.
	fault := &channelPoolGrantFaultHook{}
	client.AddHook(fault)

	coordinators := make([]*channelWaitCoordinator, 0, 2)
	t.Cleanup(func() {
		for _, coordinator := range coordinators {
			coordinator.cleanupMu.Lock()
			coordinator.pendingDispatchCleanup = nil
			coordinator.cleanupMu.Unlock()
		}
		_ = client.Del(context.Background(), totalKey, sharedPoolKey, independentPoolKey).Err()
	})

	healthyShared := "healthy-shared|42"
	healthyIndependent := "healthy-independent|43"
	expiry := float64(time.Now().Add(channelCapacityLeaseTTL).UnixMilli())
	require.NoError(t, client.ZAdd(ctx, totalKey, &redis.Z{Score: expiry, Member: healthyShared}).Err())
	require.NoError(t, client.ZAdd(ctx, sharedPoolKey, &redis.Z{Score: expiry, Member: healthyShared}).Err())
	require.NoError(t, client.ZAdd(ctx, independentPoolKey, &redis.Z{Score: expiry, Member: healthyIndependent}).Err())

	for _, tc := range []struct {
		name       string
		allocation model.ChannelAllocation
		poolKey    string
	}{
		{name: "shared pool entry 42", allocation: shared, poolKey: sharedPoolKey},
		{name: "independent pool entry 43", allocation: independent, poolKey: independentPoolKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := ChannelWaitCandidate{ChannelID: channelID, Allocation: tc.allocation}
			require.NoError(t, client.Del(ctx, channelWaitGlobalKey, channelWaitUserKey(42), candidate.queueKey()).Err())

			entry := channelWaitTestEntry(42, candidate)
			entry.candidateQueues = []string{candidate.queueKey()}
			entry.redisQueues = []string{candidate.queueKey()}

			coordinator := newChannelWaitCoordinator(client)
			coordinator.running = true
			coordinators = append(coordinators, coordinator)
			coordinator.entries = []*channelWaitEntry{entry}

			require.NoError(t, client.ZAdd(ctx, channelWaitGlobalKey, &redis.Z{Score: expiry, Member: entry.id}).Err())
			require.NoError(t, client.ZAdd(ctx, channelWaitUserKey(42), &redis.Z{Score: expiry, Member: entry.id}).Err())
			require.NoError(t, client.ZAdd(ctx, candidate.queueKey(), &redis.Z{Score: 1, Member: entry.id}).Err())

			// Snapshot the untouched healthy holders so the final assertion can
			// require exact restoration rather than an empty pool. The queue
			// ticket must also be removed once the bounded cleanup finishes.
			baseline := func() map[string][]string {
				snapshot := make(map[string][]string, 4)
				for _, key := range []string{totalKey, sharedPoolKey, independentPoolKey, candidate.queueKey()} {
					members, err := client.ZRange(ctx, key, 0, -1).Result()
					require.NoError(t, err)
					snapshot[key] = members
				}
				return snapshot
			}
			before := baseline()
			before[candidate.queueKey()] = nil

			fault.lostReply.Store(true)
			fault.failCleanup.Store(true)
			t.Cleanup(func() { fault.failCleanup.Store(false); fault.lostReply.Store(false) })

			coordinator.mu.Lock()
			diagnostics := coordinator.dispatchLocked(time.Now(), true)
			coordinator.mu.Unlock()
			logChannelWaitDispatchFailures(diagnostics)

			select {
			case result := <-entry.result:
				assert.Nil(t, result.grant, "a lost reply must not hand out a lease")
				require.NotNil(t, result.err)
				assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, result.err.GetErrorCode())
			default:
				t.Fatal("lost pool admission must terminate the waiter immediately")
			}

			// The first cleanup pass was injected to fail transiently. The
			// bounded worker retries until the exact original identities are
			// removed, without replaying admission.
			fault.failCleanup.Store(false)
			require.Eventually(t, func() bool {
				after := baseline()
				for key, members := range before {
					if !slices.Equal(members, after[key]) {
						return false
					}
				}
				return true
			}, 5*time.Second, 10*time.Millisecond, "bounded cleanup retries the exact original identities")
		})
	}

	t.Run("pre-commit failure removes the original waiting ticket", func(t *testing.T) {
		candidate := ChannelWaitCandidate{ChannelID: channelID, Allocation: shared}
		entry := channelWaitTestEntry(42, candidate)
		entry.candidateQueues = []string{candidate.queueKey()}
		entry.redisQueues = []string{candidate.queueKey()}
		for _, key := range []string{channelWaitGlobalKey, channelWaitUserKey(42), candidate.queueKey()} {
			require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: expiry, Member: entry.id}).Err())
		}
		coordinator := newChannelWaitCoordinator(client)
		coordinator.entries = []*channelWaitEntry{entry}
		coordinators = append(coordinators, coordinator)
		fault.failBefore.Store(true)
		fault.failCleanup.Store(true)
		t.Cleanup(func() { fault.failCleanup.Store(false); fault.failBefore.Store(false) })

		coordinator.mu.Lock()
		diagnostics := coordinator.dispatchLocked(time.Now(), true)
		coordinator.mu.Unlock()
		logChannelWaitDispatchFailures(diagnostics)

		select {
		case result := <-entry.result:
			assert.Nil(t, result.grant)
			require.NotNil(t, result.err)
			assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, result.err.GetErrorCode())
		default:
			t.Fatal("pre-commit pool admission failure must terminate the waiter immediately")
		}

		// The admission never committed, so the original ticket is still at the
		// head of the pool queue. The bounded cleanup retries its removal.
		fault.failCleanup.Store(false)
		require.Eventually(t, func() bool {
			return client.ZCard(ctx, candidate.queueKey()).Val() == 0 &&
				client.ZCard(ctx, channelWaitGlobalKey).Val() == 0 &&
				client.ZCard(ctx, channelWaitUserKey(42)).Val() == 0
		}, 5*time.Second, 10*time.Millisecond, "bounded cleanup retries the original waiting ticket")
	})
}

// TestChannelWaitDispatchCleanupQueuesPastWorkerLimit proves a ninth cleanup
// request is retained in coordinator state when all bounded worker slots are
// busy, and is started as soon as a slot frees.
func TestChannelWaitDispatchCleanupQueuesPastWorkerLimit(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	ctx := t.Context()

	coordinator := newChannelWaitCoordinator(client)
	release := make(chan struct{})
	var blockers sync.WaitGroup
	blockers.Add(channelWaitDispatchCleanupWorkers)
	for range channelWaitDispatchCleanupWorkers {
		coordinator.cleanupWorkers.Add(1)
		go func() {
			blockers.Done()
			<-release
			coordinator.cleanupWorkers.Add(-1)
			coordinator.drainPendingDispatchCleanup()
		}()
	}
	blockers.Wait()

	const owner = "overflow-owner"
	receiptKey := channelWaitGrantKey(owner)
	require.NoError(t, client.HSet(ctx, receiptKey, "owner", owner, "index", 1, "probe", 0).Err())
	queued := channelWaitDispatchFailure{
		cleanup:  &poolWaitOwnerCleanup{owner: owner, receiptKeys: []string{receiptKey}},
		deadline: time.Now().Add(channelCapacityLeaseTTL),
	}
	assert.True(t, coordinator.scheduleDispatchCleanup(queued), "a saturated pool queues the request instead of dropping it")
	coordinator.cleanupMu.Lock()
	assert.Len(t, coordinator.pendingDispatchCleanup, 1, "the ninth cleanup is retained in coordinator state")
	coordinator.cleanupMu.Unlock()

	close(release)
	require.Eventually(t, func() bool {
		return client.Exists(ctx, receiptKey).Val() == 0
	}, 3*time.Second, 10*time.Millisecond, "queued cleanup runs as soon as a worker slot frees")
}

// TestChannelWaitCleanupQueueKeepsLiveDeadlines proves a saturated cleanup
// queue prunes only entries whose deadline has already passed, never a
// still-valid request that entered without an explicit deadline.
func TestChannelWaitCleanupQueueKeepsLiveDeadlines(t *testing.T) {
	coordinator := newChannelWaitCoordinator(&redis.Client{})
	expired := channelWaitDispatchFailure{
		cleanup:  &poolWaitOwnerCleanup{owner: "expired-owner"},
		deadline: time.Now().Add(-time.Second),
	}
	live := channelWaitDispatchFailure{
		cleanup: &poolWaitOwnerCleanup{owner: "live-owner"},
	}
	coordinator.cleanupMu.Lock()
	coordinator.pendingDispatchCleanup = make([]channelWaitDispatchFailure, channelWaitDispatchCleanupQueueLimit)
	for i := range coordinator.pendingDispatchCleanup {
		coordinator.pendingDispatchCleanup[i] = expired
	}
	coordinator.cleanupMu.Unlock()
	coordinator.retainDispatchCleanup(live)
	coordinator.cleanupMu.Lock()
	defer coordinator.cleanupMu.Unlock()
	require.Len(t, coordinator.pendingDispatchCleanup, 1, "expired entries are pruned and the live request is kept")
	assert.False(t, coordinator.pendingDispatchCleanup[0].deadline.IsZero(), "enqueue pins a real deadline for a live request")
	assert.Equal(t, "live-owner", coordinator.pendingDispatchCleanup[0].cleanup.owner)
}

// TestChannelWaitPoolMoveConfirmedRedispatchesHead proves a confirmed queue
// migration grants the newly eligible head in the same dispatchLocked cycle
// instead of waiting for the 1s recovery tick.
func TestChannelWaitPoolMoveConfirmedRedispatchesHead(t *testing.T) {
	client, channelID, channel := channelPoolWaitFixture(t)
	ctx := t.Context()
	candidateAllocation, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok, "entry 43 has its own pool")
	require.NotNil(t, candidateAllocation.MaxConcurrentRequests)

	candidate := ChannelWaitCandidate{ChannelID: channelID, Allocation: candidateAllocation}
	oldQueue := channelCapacityPoolKey(channelID, 0)
	newQueue := candidate.queueKey()
	require.NotEqual(t, oldQueue, newQueue)

	expiry := time.Now().Add(channelWaitTicketLeaseTTL)
	entry := channelWaitTestEntry(43, candidate)
	entry.candidateQueues = []string{oldQueue}
	entry.redisQueues = []string{oldQueue}
	for _, key := range []string{channelWaitGlobalKey, channelWaitUserKey(43)} {
		require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(expiry.UnixMilli()), Member: entry.id}).Err())
	}
	require.NoError(t, client.ZAdd(ctx, oldQueue, &redis.Z{Score: 1, Member: entry.id}).Err())

	coordinator := newChannelWaitCoordinator(client)
	coordinator.entries = []*channelWaitEntry{entry}
	t.Cleanup(func() {
		_ = client.Del(context.Background(), channelWaitGlobalKey, channelWaitUserKey(43), oldQueue, newQueue).Err()
	})

	coordinator.mu.Lock()
	diagnostics := coordinator.dispatchLocked(time.Now(), true)
	coordinator.mu.Unlock()
	logChannelWaitDispatchFailures(diagnostics)

	select {
	case result := <-entry.result:
		require.Nil(t, result.err)
		require.NotNil(t, result.grant, "the confirmed move re-dispatched the head in the same cycle")
		result.grant.Lease.Release()
	default:
		t.Fatal("confirmed queue move did not re-dispatch the head within the same cycle")
	}
}

// channelOrdinaryGrantFaultHook injects a lost admission reply (after commit)
// followed by a failed cleanup pipeline, for the ordinary channel queue.
type channelOrdinaryGrantFaultHook struct {
	lostReply    atomic.Bool
	failCleanup  atomic.Bool
	failPipeline atomic.Bool
}

func (h *channelOrdinaryGrantFaultHook) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return ctx, nil
}

func (h *channelOrdinaryGrantFaultHook) AfterProcess(_ context.Context, cmd redis.Cmder) error {
	if h.failCleanup.Load() {
		switch cmd.Name() {
		case "eval", "evalsha", "del", "zrem":
			return errors.New("injected transient ordinary cleanup failure")
		}
	}
	return nil
}

func (h *channelOrdinaryGrantFaultHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}

func (h *channelOrdinaryGrantFaultHook) AfterProcessPipeline(_ context.Context, cmds []redis.Cmder) error {
	if h.lostReply.CompareAndSwap(true, false) {
		for _, cmd := range cmds {
			if cmd.Name() != "eval" && cmd.Name() != "evalsha" {
				continue
			}
			for _, arg := range cmd.Args() {
				if script, ok := arg.(string); ok && strings.Contains(script, "ARGV[index+4]") {
					cmd.SetErr(errors.New("injected lost ordinary admission reply"))
					return nil
				}
			}
		}
		return nil
	}
	if h.failPipeline.Load() {
		// Only the post-dispatch cleanup pipeline carries DEL/ZREM; the
		// admission pipeline never does.
		for _, cmd := range cmds {
			if cmd.Name() == "del" || cmd.Name() == "zrem" {
				h.failPipeline.Store(false)
				return errors.New("injected failed cleanup pipeline")
			}
		}
	}
	return nil
}

func TestChannelWaitOrdinaryGrantLostReplyRetriesExactCleanup(t *testing.T) {
	server := miniredis.RunT(t)
	now := time.Now().UTC().Truncate(time.Second)
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	ctx := t.Context()

	const channelID = 78101
	const userID = 11
	expiry := time.Now().Add(channelCapacityLeaseTTL).UnixMilli()

	for _, receiptOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "unconfirmed owner", true: "delivered receipt"}[receiptOnly], func(t *testing.T) {
			require.NoError(t, client.Del(ctx, channelWaitGlobalKey, channelWaitUserKey(userID), channelWaitQueueKey(channelID), channelWaitBusyKey(channelID), channelCapacityKey(channelID)).Err())
			candidate := ChannelWaitCandidate{ChannelID: channelID, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
			entry := channelWaitTestEntry(userID, candidate)
			entry.candidateQueues = []string{channelWaitQueueKey(channelID)}
			entry.redisQueues = []string{channelWaitQueueKey(channelID)}
			for _, key := range []string{channelWaitGlobalKey, channelWaitUserKey(userID), channelWaitQueueKey(channelID)} {
				require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(expiry), Member: entry.id}).Err())
			}
			coordinator := newChannelWaitCoordinator(client)
			coordinator.entries = []*channelWaitEntry{entry}
			fault := &channelOrdinaryGrantFaultHook{}
			fault.lostReply.Store(!receiptOnly)
			fault.failCleanup.Store(!receiptOnly)
			fault.failPipeline.Store(true)
			client.AddHook(fault)
			t.Cleanup(func() { fault.failCleanup.Store(false); fault.failPipeline.Store(false); fault.lostReply.Store(false) })

			coordinator.mu.Lock()
			diagnostics := coordinator.dispatchLocked(time.Now(), true)
			coordinator.mu.Unlock()
			logChannelWaitDispatchFailures(diagnostics)

			result := <-entry.result
			if receiptOnly {
				require.Nil(t, result.err)
				require.NotNil(t, result.grant)
				t.Cleanup(result.grant.Lease.Release)
			} else {
				assert.Nil(t, result.grant)
				require.NotNil(t, result.err)
				assert.Equal(t, types.ErrorCodeChannelCapacityUnavailable, result.err.GetErrorCode())
			}

			fault.failCleanup.Store(false)
			require.Eventually(t, func() bool {
				owners, err := client.ZRange(ctx, channelCapacityKey(channelID), 0, -1).Result()
				if err != nil {
					return false
				}
				if receiptOnly {
					return len(owners) == 1 && owners[0] == result.grant.Lease.owner && client.Exists(ctx, channelWaitGrantKey(result.grant.Lease.owner)).Val() == 0
				}
				return len(owners) == 0 && client.ZCard(ctx, channelWaitQueueKey(channelID)).Val() == 0
			}, 5*time.Second, 10*time.Millisecond, "bounded cleanup retries the exact ordinary identities")
		})
	}
}

// TestChannelWaitPoolWaiterIsolatedFromOrdinaryLocalDispatch proves a pool
// waiter whose independent Key pool is full is not granted by the channel-wide
// local scheduler even though the shared channel limit still has room.
func TestChannelWaitPoolWaiterIsolatedFromOrdinaryLocalDispatch(t *testing.T) {
	_, channelID, channel := channelPoolWaitFixture(t)
	common.RedisEnabled, common.RDB = false, nil

	independent, ok := channel.ChannelAllocationByPosition(1)
	require.True(t, ok)
	require.NotNil(t, independent.MaxConcurrentRequests)
	require.Equal(t, 2, *independent.MaxConcurrentRequests)

	pool := channelCapacityPool{channelID: channelID, entryID: independent.EntryID}
	localChannelPools.Lock()
	localChannelPools.active[pool] = 2
	localChannelPools.Unlock()
	t.Cleanup(func() {
		localChannelPools.Lock()
		delete(localChannelPools.active, pool)
		localChannelPools.Unlock()
	})

	candidate := ChannelWaitCandidate{ChannelID: channelID, Allocation: independent}
	entry := channelWaitTestEntry(43, candidate)
	coordinator := newChannelWaitCoordinator(nil)
	coordinator.entries = []*channelWaitEntry{entry}

	coordinator.mu.Lock()
	coordinator.dispatchLocked(time.Now(), true)
	coordinator.mu.Unlock()

	select {
	case result := <-entry.result:
		if result.grant != nil {
			result.grant.Lease.Release()
		}
		t.Fatalf("full independent Key pool was bypassed by the ordinary channel scheduler: %+v", result)
	default:
	}
	require.Len(t, coordinator.entries, 1, "the pool waiter stays queued on the pool path")
}
