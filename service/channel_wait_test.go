package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupChannelWaitLocal(t *testing.T) *channelWaitCoordinator {
	t.Helper()
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	require.NoError(t, client.HSet(t.Context(), "new-api:capacity:{leases}:epoch:v3", "run_id", "", "ready_at", 0).Err())
	t.Cleanup(func() { common.RDB, common.RedisEnabled = oldClient, oldEnabled; assert.NoError(t, client.Close()) })
	c := newChannelWaitCoordinator(common.RDB)
	// Drive dispatch explicitly to exercise exact handoff/cancellation order;
	// no scheduler sleeps or performance assertions are needed.
	c.running = true
	redisChannelWait.Lock()
	previous := redisChannelWait.coordinator
	redisChannelWait.coordinator = c
	redisChannelWait.Unlock()
	t.Cleanup(func() { redisChannelWait.Lock(); redisChannelWait.coordinator = previous; redisChannelWait.Unlock() })
	return c
}

func channelWaitTestEntry(userID int, candidates ...ChannelWaitCandidate) *channelWaitEntry {
	return &channelWaitEntry{id: uuid.NewString(), userID: userID, ctx: context.Background(), leaseCtx: context.Background(), deadline: time.Now().Add(5 * time.Minute), candidates: candidates, result: make(chan channelWaitResult, 1)}
}

func dispatchChannelWaitTest(c *channelWaitCoordinator) {
	c.mu.Lock()
	diagnostics := c.dispatchLocked(time.Now())
	c.mu.Unlock()
	logChannelWaitDispatchFailures(diagnostics)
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
			lease, apiErr := admission.Wait(t.Context(), channelID, settings)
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
		assert.Zero(t, *ReadChannelConcurrency(t.Context(), []int{channelID})[channelID].Current)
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
			lease, apiErr := admission.Wait(ctx, channelID, settings)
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
		assert.Zero(t, *ReadChannelConcurrency(t.Context(), []int{0})[0].Current)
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
		assert.Nil(t, ReadChannelConcurrency(t.Context(), []int{72504})[72504].Current)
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
	assert.Zero(t, *ReadChannelConcurrency(t.Context(), []int{candidate.ChannelID})[candidate.ChannelID].Current)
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
	require.NoError(t, common.RDB.HSet(t.Context(), channelWaitBusyKey(candidate.ChannelID), "until", 0).Err())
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
	require.NoError(t, common.RDB.HSet(t.Context(), channelWaitBusyKey(candidate.ChannelID), "until", 0).Err())
	dispatchChannelWaitTest(c)
	grant = <-second.result
	require.NotNil(t, grant.grant)
	grant.grant.Lease.MarkUpstreamAvailable()
	grant.grant.Lease.Release()
	assert.Zero(t, common.RDB.Exists(t.Context(), channelWaitBusyKey(candidate.ChannelID)).Val())
}

func TestChannelWaitShortDeadlineKeepsOtherTicketsAlive(t *testing.T) {
	for _, action := range []string{"register", "renew"} {
		for _, samePool := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/same_pool=%t", action, samePool), func(t *testing.T) {
				require.NoError(t, i18n.Init())
				server := miniredis.RunT(t)
				clock := time.Now().Truncate(time.Millisecond)
				server.SetTime(clock)
				client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
				oldClient, oldEnabled := common.RDB, common.RedisEnabled
				common.RDB, common.RedisEnabled = client, true
				t.Cleanup(func() { common.RDB, common.RedisEnabled = oldClient, oldEnabled; assert.NoError(t, client.Close()) })
				require.NoError(t, client.HSet(t.Context(), "new-api:capacity:{leases}:epoch:v3", "run_id", "", "ready_at", 0).Err())
				first, second := newChannelWaitCoordinator(client), newChannelWaitCoordinator(client)
				first.running, second.running = true, true
				longCandidate := ChannelWaitCandidate{ChannelID: 72550, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
				shortCandidate := longCandidate
				if !samePool {
					shortCandidate.ChannelID++
				}
				for _, id := range []int{longCandidate.ChannelID, shortCandidate.ChannelID} {
					require.NoError(t, client.ZAdd(t.Context(), channelCapacityKey(id), &redis.Z{Score: float64(clock.Add(time.Minute).UnixMilli()), Member: fmt.Sprintf("%d:0:0:held|0", id)}).Err())
				}
				long := channelWaitTestEntry(72550, longCandidate)
				require.Nil(t, first.register(long, 10, 10))
				short := channelWaitTestEntry(72550, shortCandidate)
				short.deadline = time.Now().Add(5 * time.Second)
				if action == "renew" {
					short.deadline = time.Now().Add(20 * time.Second)
				}
				require.Nil(t, second.register(short, 10, 10))
				t.Cleanup(func() { first.remove(long); second.remove(short) })
				shortExpiry, err := client.ZScore(t.Context(), channelWaitGlobalKey, short.id).Result()
				require.NoError(t, err)
				redisNow, err := client.Time(t.Context()).Result()
				require.NoError(t, err)
				untilShortExpiry := time.Duration(shortExpiry-float64(redisNow.UnixMilli())) * time.Millisecond
				require.Positive(t, untilShortExpiry)
				elapsed := time.Duration(0)
				if action == "renew" {
					renewalDelay := untilShortExpiry - 100*time.Millisecond
					require.Positive(t, renewalDelay)
					server.FastForward(renewalDelay)
					elapsed = renewalDelay
					server.SetTime(clock.Add(elapsed))
					dispatchChannelWaitTest(second)
					assert.Empty(t, short.result)
					shortExpiry = client.ZScore(t.Context(), channelWaitGlobalKey, short.id).Val()
					redisNow, err = client.Time(t.Context()).Result()
					require.NoError(t, err)
					untilShortExpiry = time.Duration(shortExpiry-float64(redisNow.UnixMilli())) * time.Millisecond
					require.Positive(t, untilShortExpiry)
				}
				server.FastForward(untilShortExpiry + time.Millisecond)
				elapsed += untilShortExpiry + time.Millisecond
				server.SetTime(clock.Add(elapsed))
				// The shorter ticket has expired, but its last shared-container
				// touch cannot erase another gateway's still-live long request.
				_, err = client.ZScore(t.Context(), channelWaitGlobalKey, long.id).Result()
				require.NoError(t, err)
				_, err = client.ZScore(t.Context(), channelWaitUserKey(long.userID), long.id).Result()
				require.NoError(t, err)
				second.remove(short)
				require.NoError(t, client.ZRem(t.Context(), channelCapacityKey(longCandidate.ChannelID), fmt.Sprintf("%d:0:0:held|0", longCandidate.ChannelID)).Err())
				dispatchChannelWaitTest(first)
				select {
				case result := <-long.result:
					require.Nil(t, result.err)
					require.NotNil(t, result.grant)
					result.grant.Lease.Release()
				default:
					t.Fatal("short request expired another gateway's live queue ticket")
				}
			})
		}
	}
}

func TestChannelWaitUnlimitedProbeRetainsExclusiveOwnership(t *testing.T) {
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	clock := time.Now().Truncate(time.Millisecond)
	server.SetTime(clock)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = oldClient, oldEnabled; assert.NoError(t, client.Close()) })
	require.NoError(t, client.HSet(t.Context(), channelCapacityEpochKey, "run_id", "", "ready_at", 0).Err())
	first, second := newChannelWaitCoordinator(client), newChannelWaitCoordinator(client)
	first.running, second.running = true, true
	candidate := ChannelWaitCandidate{ChannelID: 72552}
	require.NoError(t, client.HSet(t.Context(), channelWaitBusyKey(candidate.ChannelID), "until", 0).Err())
	older, younger := channelWaitTestEntry(72552, candidate), channelWaitTestEntry(72553, candidate)
	require.Nil(t, first.register(older, 10, 10))
	require.Nil(t, second.register(younger, 10, 10))
	t.Cleanup(func() { first.remove(older); second.remove(younger) })
	dispatchChannelWaitTest(first)
	result := <-older.result
	require.Nil(t, result.err)
	require.NotNil(t, result.grant)
	probe := result.grant.Lease
	t.Cleanup(probe.Release)
	for _, elapsed := range []time.Duration{10 * time.Second, 20 * time.Second} {
		server.FastForward(10 * time.Second)
		server.SetTime(clock.Add(elapsed))
		require.True(t, probe.refreshUnlimited())
		gateUntil, err := client.HGet(t.Context(), channelWaitBusyKey(candidate.ChannelID), "probe_until").Int64()
		require.NoError(t, err)
		require.Greater(t, gateUntil, clock.Add(elapsed+10*time.Second).UnixMilli(), "the exclusive probe outlives its original 30-second gate")
		dispatchChannelWaitTest(second)
		assert.Empty(t, younger.result)
	}
	server.FastForward(11 * time.Second)
	server.SetTime(clock.Add(31 * time.Second))
	dispatchChannelWaitTest(second)
	select {
	case overlap := <-younger.result:
		if overlap.grant != nil {
			overlap.grant.Lease.Release()
		}
		t.Fatal("an unfinished probe admitted a successor after its original TTL")
	default:
	}
	probe.MarkUpstreamAvailable()
	dispatchChannelWaitTest(second)
	select {
	case successor := <-younger.result:
		require.Nil(t, successor.err)
		require.NotNil(t, successor.grant)
		assert.NoError(t, successor.grant.Lease.Context().Err())
		successor.grant.Lease.Release()
	default:
		t.Fatal("successful completion did not release the next unlimited probe")
	}
}

func TestChannelWaitProbeSuccessRaceBudgetFailureCancelsOwner(t *testing.T) {
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	clock := time.Now().Truncate(time.Millisecond)
	server.SetTime(clock)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	peer := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = oldClient, oldEnabled
		assert.NoError(t, client.Close())
		assert.NoError(t, peer.Close())
	})
	require.NoError(t, client.HSet(t.Context(), channelCapacityEpochKey, "run_id", "", "ready_at", 0).Err())
	const channelID = 72554
	member := fmt.Sprintf("%d:0:0:race-owner|0", channelID)
	lease := newChannelCapacityLease(t.Context(), channelID)
	lease.client, lease.key, lease.owner = client, channelCapacityKey(channelID), member
	lease.pool, lease.limit = &channelCapacityPool{channelID: channelID}, 1
	lease.waitCoordinator, lease.waitProbeOwner = newChannelWaitCoordinator(client), member
	lease.done = make(chan struct{})
	close(lease.done)
	t.Cleanup(lease.Release)
	require.NoError(t, client.ZAdd(t.Context(), lease.key, &redis.Z{Score: float64(clock.Add(channelCapacityLeaseTTL).UnixMilli()), Member: member}).Err())
	require.NoError(t, client.HSet(t.Context(), channelWaitBusyKey(channelID), "until", 0, "probe", member, "probe_until", clock.Add(channelCapacityLeaseTTL).UnixMilli()).Err())
	require.NoError(t, channelCapacityRenewScript.Load(t.Context(), client).Err())
	upstreamStarted, upstreamClosed := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(upstreamStarted)
		<-request.Context().Done()
		close(upstreamClosed)
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(func() { lease.cancel(context.Canceled) })
	request, err := http.NewRequestWithContext(lease.Context(), http.MethodGet, upstream.URL, nil)
	require.NoError(t, err)
	transportDone := make(chan error, 1)
	go func() {
		response, requestErr := upstream.Client().Do(request)
		if response != nil {
			response.Body.Close()
		}
		transportDone <- requestErr
	}()
	select {
	case <-upstreamStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream request did not reach its cancellation barrier")
	}
	releaseRetry := make(chan struct{})
	var releaseOnce sync.Once
	fault := &capacityProbeRenewRaceHook{lease: lease, peer: peer, busyKey: channelWaitBusyKey(channelID), retryStarted: make(chan struct{}), releaseRetry: releaseRetry}
	client.AddHook(fault)
	renewed, renewDone := make(chan bool, 1), make(chan struct{})
	go func() { defer close(renewDone); renewed <- lease.renew() }()
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseRetry) })
		lease.cancel(context.Canceled)
		select {
		case <-renewDone:
		case <-time.After(3 * time.Second):
			t.Error("renewal did not exit during fixture cleanup")
		}
	})
	select {
	case <-fault.retryStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("probe success did not enter the canonical-owner retry")
	}
	lease.budgetMu.Lock()
	lease.renewalBudget = time.Now().Add(-time.Nanosecond)
	lease.budgetMu.Unlock()
	releaseOnce.Do(func() { close(releaseRetry) })
	select {
	case ok := <-renewed:
		assert.False(t, ok)
	case <-time.After(3 * time.Second):
		t.Fatal("confirmation retry did not return")
	}
	require.Equal(t, 2, fault.calls)
	require.NotNil(t, lease.Err(), "confirmation budget exhaustion must cancel, not only stop renewal")
	assert.ErrorIs(t, lease.Context().Err(), context.Canceled)
	select {
	case <-upstreamClosed:
	case <-time.After(3 * time.Second):
		t.Fatal("unconfirmed finite owner did not physically close its upstream request")
	}
	select {
	case requestErr := <-transportDone:
		require.Error(t, requestErr)
	case <-time.After(3 * time.Second):
		t.Fatal("unconfirmed owner's transport did not exit")
	}
	lease.Release()
	successor, apiErr := AcquireChannelCapacity(t.Context(), channelID, dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)})
	require.Nil(t, apiErr)
	t.Cleanup(successor.Release)
	lease.Release()
	assert.NoError(t, successor.Context().Err())
	assert.EqualValues(t, 1, client.ZCard(t.Context(), lease.key).Val())
}

type capacityProbeRenewRaceHook struct {
	lease        *ChannelCapacityLease
	peer         *redis.Client
	busyKey      string
	calls        int
	retryStarted chan struct{}
	releaseRetry <-chan struct{}
}

func (hook *capacityProbeRenewRaceHook) BeforeProcess(ctx context.Context, command redis.Cmder) (context.Context, error) {
	if command.Name() != "evalsha" || len(command.Args()) < 2 || command.Args()[1] != channelCapacityRenewScript.Hash() {
		return ctx, nil
	}
	hook.calls++
	if hook.calls == 1 {
		// Model success clearing the Redis gate after the lease read the probe
		// but before its atomic owner+probe renewal executes.
		if err := channelWaitProbeScript.Run(context.Background(), hook.peer, []string{hook.busyKey}, hook.lease.waitProbeOwner, "success", channelWaitNotifications).Err(); err != nil {
			return ctx, err
		}
		hook.lease.waitProbeAvailable.Store(true)
		return ctx, nil
	}
	if hook.calls == 2 {
		close(hook.retryStarted)
		<-hook.releaseRetry
		return ctx, context.DeadlineExceeded
	}
	return ctx, nil
}

func (*capacityProbeRenewRaceHook) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (*capacityProbeRenewRaceHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*capacityProbeRenewRaceHook) AfterProcessPipeline(context.Context, []redis.Cmder) error {
	return nil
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

func TestChannelWaitQueueMovePreservesOriginalTicketLifetimeAndFIFO(t *testing.T) {
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	clock := time.Now().Truncate(time.Millisecond)
	server.SetTime(clock)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	coordinator := newChannelWaitCoordinator(client)
	coordinator.running = true
	require.NoError(t, client.HSet(t.Context(), "new-api:capacity:{leases}:epoch:v3", "run_id", "", "ready_at", 0).Err())
	t.Cleanup(func() {
		coordinator.mu.Lock()
		entries := slices.Clone(coordinator.entries)
		coordinator.mu.Unlock()
		for _, entry := range entries {
			coordinator.remove(entry)
		}
		common.RDB, common.RedisEnabled = oldClient, oldEnabled
		require.NoError(t, client.Close())
	})

	const oldChannelID, newChannelID, userID = 72540, 72541, 72542
	oldCandidate := ChannelWaitCandidate{ChannelID: oldChannelID, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	newCandidate := ChannelWaitCandidate{ChannelID: newChannelID, Settings: oldCandidate.Settings}
	for _, channelID := range []int{oldChannelID, newChannelID} {
		member := fmt.Sprintf("%d:0:0:held|0", channelID)
		require.NoError(t, client.ZAdd(t.Context(), channelCapacityKey(channelID), &redis.Z{Score: float64(clock.Add(2 * time.Minute).UnixMilli()), Member: member}).Err())
	}
	entry := channelWaitTestEntry(userID, oldCandidate)
	entry.deadline = time.Now().Add(35 * time.Second)
	require.Nil(t, coordinator.register(entry, 10, 2))
	originalSequence, err := client.ZScore(t.Context(), channelWaitQueueKey(oldChannelID), entry.id).Result()
	require.NoError(t, err)
	originalDeadline := float64(clock.Add(35 * time.Second).UnixMilli())
	initialExpiry, err := client.ZScore(t.Context(), channelWaitGlobalKey, entry.id).Result()
	require.NoError(t, err)
	// Liveness is only 30 seconds. Capture the separate immutable server
	// deadline, not that first short-lived score, as the renewal ceiling.
	ticketKey := "new-api:capacity:{leases}:wait:ticket:" + entry.id
	serverDeadline, err := client.HGet(t.Context(), ticketKey, "deadline").Int64()
	require.NoError(t, err)
	assert.LessOrEqual(t, initialExpiry, float64(serverDeadline))
	assert.LessOrEqual(t, float64(serverDeadline), originalDeadline)

	// A live heartbeat refreshes the short global/user ticket but never changes
	// the original sequence or request deadline.
	server.FastForward(10 * time.Second)
	server.SetTime(clock.Add(10 * time.Second))
	dispatchChannelWaitTest(coordinator)
	assert.Equal(t, originalSequence, client.ZScore(t.Context(), channelWaitQueueKey(oldChannelID), entry.id).Val())
	heartbeatDeadline, err := client.HGet(t.Context(), ticketKey, "deadline").Int64()
	require.NoError(t, err)
	assert.Equal(t, serverDeadline, heartbeatDeadline, "heartbeat retains the first server deadline")

	// The channel/pool selection changes while this same waiter is queued. Its
	// atomic move transfers the original FIFO score, not a new registration.
	entry.candidates[0] = newCandidate
	server.FastForward(20 * time.Second)
	server.SetTime(clock.Add(30 * time.Second))
	dispatchChannelWaitTest(coordinator)
	_, err = client.ZScore(t.Context(), channelWaitQueueKey(oldChannelID), entry.id).Result()
	assert.ErrorIs(t, err, redis.Nil, "the obsolete pool membership is removed by the move")
	assert.Equal(t, originalSequence, client.ZScore(t.Context(), channelWaitQueueKey(newChannelID), entry.id).Val())
	globalExpiry, err := client.ZScore(t.Context(), channelWaitGlobalKey, entry.id).Result()
	require.NoError(t, err)
	userExpiry, err := client.ZScore(t.Context(), channelWaitUserKey(userID), entry.id).Result()
	require.NoError(t, err)
	assert.Equal(t, globalExpiry, userExpiry, "global and per-user liveness tickets move together")
	movedDeadline, err := client.HGet(t.Context(), ticketKey, "deadline").Int64()
	require.NoError(t, err)
	assert.Equal(t, serverDeadline, movedDeadline, "a pool move retains the first server deadline")
	assert.LessOrEqual(t, globalExpiry, float64(serverDeadline), "liveness cannot exceed the first server deadline")
	assert.LessOrEqual(t, globalExpiry, originalDeadline, "a heartbeat cannot extend past the original request deadline")
	select {
	case result := <-entry.result:
		t.Fatalf("the queue move unexpectedly granted work: %+v", result)
	default:
	}

	// Redis time crosses the original deadline while the gateway wall clock
	// does not. The liveness heartbeat must not resurrect this expired ticket.
	server.FastForward(6 * time.Second)
	server.SetTime(clock.Add(36 * time.Second))
	dispatchChannelWaitTest(coordinator)
	for _, key := range []string{channelWaitGlobalKey, channelWaitUserKey(userID), channelWaitQueueKey(newChannelID)} {
		_, err := client.ZScore(t.Context(), key, entry.id).Result()
		assert.ErrorIs(t, err, redis.Nil, "expired tickets are terminal and removed from every live membership")
	}
	assert.Zero(t, client.Exists(t.Context(), ticketKey).Val(), "terminal expiry removes the ticket metadata too")
	select {
	case result := <-entry.result:
		assert.Nil(t, result.grant)
		require.NotNil(t, result.err)
		assert.Equal(t, types.ErrorCodeChannelCapacityWaitTimeout, result.err.GetErrorCode())
	default:
		t.Fatal("the waiter was not removed at its original request deadline")
	}
}

func TestChannelWaitExpiredUserTicketCannotBeRenewed(t *testing.T) {
	coordinator := setupChannelWaitLocal(t)
	candidate := ChannelWaitCandidate{ChannelID: 72543, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
	entry := channelWaitTestEntry(72543, candidate)
	require.Nil(t, coordinator.register(entry, 10, 2))
	t.Cleanup(func() { coordinator.remove(entry) })
	clock, err := common.RDB.Time(t.Context()).Result()
	require.NoError(t, err)
	require.NoError(t, common.RDB.ZAdd(t.Context(), channelWaitUserKey(entry.userID), &redis.Z{Score: float64(clock.UnixMilli() - 1), Member: entry.id}).Err())
	dispatchChannelWaitTest(coordinator)
	select {
	case result := <-entry.result:
		if result.grant != nil {
			result.grant.Lease.Release()
		}
		assert.Nil(t, result.grant, "a live global ticket cannot revive its expired per-user ticket")
		require.NotNil(t, result.err)
		assert.Equal(t, types.ErrorCodeChannelCapacityWaitTimeout, result.err.GetErrorCode())
	default:
		t.Fatal("the invalid ticket kept its FIFO position instead of terminating")
	}
	for _, key := range []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitQueueKey(candidate.ChannelID)} {
		_, err := common.RDB.ZScore(t.Context(), key, entry.id).Result()
		assert.ErrorIs(t, err, redis.Nil)
	}
}

func TestChannelWaitPoolMoveRespectsYoungerTargetWaiter(t *testing.T) {
	coordinator := setupChannelWaitLocal(t)
	settings := dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}
	source := ChannelWaitCandidate{ChannelID: 72544, Settings: settings}
	target := ChannelWaitCandidate{ChannelID: 72545, Settings: settings}
	sourceOwner, apiErr := AcquireChannelCapacity(t.Context(), source.ChannelID, settings)
	require.Nil(t, apiErr)
	t.Cleanup(sourceOwner.Release)
	targetOwner, apiErr := AcquireChannelCapacity(t.Context(), target.ChannelID, settings)
	require.Nil(t, apiErr)
	t.Cleanup(targetOwner.Release)
	older := channelWaitTestEntry(72544, source)
	younger := channelWaitTestEntry(72545, target)
	require.Nil(t, coordinator.register(older, 10, 2))
	require.Nil(t, coordinator.register(younger, 10, 2))
	t.Cleanup(func() { coordinator.remove(older); coordinator.remove(younger) })
	olderSequence := older.sequence
	older.candidates[0] = target
	dispatchChannelWaitTest(coordinator)
	assert.Empty(t, older.result)
	assert.Empty(t, younger.result)
	assert.Equal(t, float64(olderSequence), common.RDB.ZScore(t.Context(), channelWaitQueueKey(target.ChannelID), older.id).Val())
	assert.Less(t, olderSequence, younger.sequence)
	targetOwner.Release()
	dispatchChannelWaitTest(coordinator)
	select {
	case result := <-older.result:
		require.Nil(t, result.err)
		require.NotNil(t, result.grant)
		t.Cleanup(result.grant.Lease.Release)
		assert.Empty(t, younger.result, "a younger target-pool waiter cannot overtake the moved older ticket")
		result.grant.Lease.Release()
	default:
		t.Fatal("the moved older ticket did not acquire target capacity first")
	}
	dispatchChannelWaitTest(coordinator)
	select {
	case result := <-younger.result:
		require.Nil(t, result.err)
		require.NotNil(t, result.grant)
		result.grant.Lease.Release()
	default:
		t.Fatal("the younger waiter did not acquire after the moved owner's cleanup")
	}
}

func TestChannelWaitSequenceExpiryKeepsReentrantRequestAhead(t *testing.T) {
	for _, newcomerFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("newcomer_first=%t", newcomerFirst), func(t *testing.T) {
			require.NoError(t, i18n.Init())
			server := miniredis.RunT(t)
			clock := time.Now().Truncate(time.Millisecond)
			server.SetTime(clock)
			client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
			oldClient, oldEnabled := common.RDB, common.RedisEnabled
			common.RDB, common.RedisEnabled = client, true
			coordinator := newChannelWaitCoordinator(client)
			coordinator.running = true
			t.Cleanup(func() { common.RDB, common.RedisEnabled = oldClient, oldEnabled; require.NoError(t, client.Close()) })
			require.NoError(t, client.HSet(t.Context(), "new-api:capacity:{leases}:epoch:v3", "run_id", "", "ready_at", 0).Err())
			require.NoError(t, client.Set(t.Context(), channelWaitSequenceKey, 99, 30*time.Second).Err())
			candidate := ChannelWaitCandidate{ChannelID: 72546, Settings: dto.ChannelSettings{MaxConcurrentRequests: common.GetPointer(1)}}
			first := channelWaitTestEntry(72546, candidate)
			require.Nil(t, coordinator.register(first, 10, 2))
			t.Cleanup(func() { coordinator.remove(first) })
			assert.EqualValues(t, 100, first.sequence)
			sequenceTTL, err := client.PTTL(t.Context(), channelWaitSequenceKey).Result()
			require.NoError(t, err)
			assert.Equal(t, time.Duration(-1), sequenceTTL, "registration persists ordering metadata, not a liveness gate")
			dispatchChannelWaitTest(coordinator)
			select {
			case result := <-first.result:
				require.Nil(t, result.err)
				require.NotNil(t, result.grant)
				result.grant.Lease.Release()
			default:
				t.Fatal("initial queue episode did not grant")
			}
			server.FastForward(31 * time.Second)
			server.SetTime(clock.Add(31 * time.Second))
			sequence, err := client.Get(t.Context(), channelWaitSequenceKey).Int64()
			require.NoError(t, err)
			assert.Equal(t, first.sequence, sequence, "the ordering watermark survives an idle lease TTL")
			sequenceTTL, err = client.PTTL(t.Context(), channelWaitSequenceKey).Result()
			require.NoError(t, err)
			assert.Equal(t, time.Duration(-1), sequenceTTL)
			require.NoError(t, client.HSet(t.Context(), "new-api:capacity:{leases}:epoch:v3", "run_id", "", "ready_at", 0).Err())
			// No live tickets remain. A still-running older request can reenter
			// before OR after a newcomer registers; the ordering age cannot reset
			// when the old short sequence-key TTL would have elapsed.
			reentered := channelWaitTestEntry(72546, candidate)
			reentered.sequence = first.sequence
			newcomer := channelWaitTestEntry(72547, candidate)
			order := []*channelWaitEntry{reentered, newcomer}
			if newcomerFirst {
				order[0], order[1] = order[1], order[0]
			}
			for _, entry := range order {
				require.Nil(t, coordinator.register(entry, 10, 2))
			}
			t.Cleanup(func() { coordinator.remove(reentered); coordinator.remove(newcomer) })
			assert.Greater(t, newcomer.sequence, reentered.sequence, "new ticket age remains newer regardless of registration order after the idle gap")
			dispatchChannelWaitTest(coordinator)
			select {
			case result := <-reentered.result:
				require.Nil(t, result.err)
				require.NotNil(t, result.grant)
				assert.Empty(t, newcomer.result)
				result.grant.Lease.Release()
			default:
				t.Fatal("sequence-key expiry let a new request overtake the reentered older request")
			}
			dispatchChannelWaitTest(coordinator)
			select {
			case result := <-newcomer.result:
				require.Nil(t, result.err)
				require.NotNil(t, result.grant)
				result.grant.Lease.Release()
			default:
				t.Fatal("new request did not grant after the old request's cleanup")
			}
		})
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
	fault := &capacityRedisFaultHook{afterPipeline: func() {
		assert.EqualValues(t, 1, common.RDB.ZCard(t.Context(), channelCapacityKey(candidate.ChannelID)).Val(), "cancellation occurs after the actual Lua grant")
		cancel()
	}}
	fault.afterPipelineOnce.Store(true)
	common.RDB.AddHook(fault)
	dispatchChannelWaitTest(c)
	// The reply hook cancels after Redis commits the grant and before dispatch
	// can publish the buffered result. The waiter cannot win a scheduler race.
	got := <-result
	assert.Nil(t, got.grant)
	require.NotNil(t, got.err)
	replacement, apiErr := AcquireChannelCapacity(context.Background(), candidate.ChannelID, candidate.Settings)
	require.Nil(t, apiErr)
	replacement.Release()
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
			lease, apiErr := admission.Wait(requestCtx, id, candidate.Settings)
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
			lease, apiErr := next.Wait(t.Context(), id, candidate.Settings)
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
