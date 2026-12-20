package service

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

const (
	channelWaitGlobalKey        = "new-api:channel-wait:active"
	channelWaitSequenceKey      = "new-api:channel-wait:sequence"
	channelWaitNotifications    = "new-api:channel-wait:wake"
	channelWaitRecoveryInterval = time.Second
	channelWaitCandidateBatch   = 256
	// channelWaitShutdownTimeout bounds the graceful shutdown sweep that removes
	// this node's queued Redis tickets before the HTTP server drains.
	channelWaitShutdownTimeout = 2 * time.Second
)

// channelWaitTicketLeaseTTL bounds how long a queued Redis ticket stays at
// the head of a queue without a renewal from its gateway. A ticket that is
// lost to SIGKILL or a crash expires within this lease instead of the full
// wait deadline, so peers are not blocked for minutes. Live waiters keep
// their ticket alive through the coordinator's periodic renewal pipeline.
var channelWaitTicketLeaseTTL = 10 * time.Second

// ChannelWaitCandidate contains a policy-approved candidate snapshot. A grant is
// an admission reservation, not authorization: the caller must revalidate its
// current group/key/model/pin policy before using the returned lease.
type ChannelWaitCandidate struct {
	ChannelID  int
	Settings   dto.ChannelSettings
	Allocation model.ChannelAllocation
}

type ChannelWaitGrant struct {
	ChannelID  int
	Lease      *ChannelCapacityLease
	Allocation model.ChannelAllocation
}

// ChannelWaiter belongs to one relay request. Repeated upstream busy responses
// reuse it, so they cannot reset the original waiting deadline. It never reads
// or writes billing state, response bytes, or channel selection policy.
type ChannelWaiter struct {
	ctx         context.Context
	cancel      context.CancelFunc
	userID      int
	internal    bool
	mu          sync.Mutex
	deadline    time.Time
	duration    time.Duration
	maxTotal    int
	maxUser     int
	coordinator *channelWaitCoordinator
	ticketID    string
	sequence    int64
}

type channelWaitResult struct {
	grant *ChannelWaitGrant
	err   *types.NewAPIError
}

type channelWaitEntry struct {
	id              string
	userID          int
	ctx             context.Context
	cancel          context.CancelFunc
	leaseCtx        context.Context
	deadline        time.Time
	candidates      []ChannelWaitCandidate
	result          chan channelWaitResult
	sequence        int64
	candidateOffset int
	// Redis queue membership is acknowledged separately from configuration.
	// An ambiguous move retains every possible key until a later move confirms
	// its removal; cancellation and shutdown must also see that union.
	queueMu         sync.Mutex
	redisQueues     []string
	candidateQueues []string
	movePending     bool
}

type channelUpstreamGate struct {
	until    time.Time
	expires  time.Time
	attempts int
	probe    string
}

// A coordinator has one notification listener and recovery clock, irrespective
// of queue length. Waiters park on their own result channel, never a Redis
// blocking command or a periodic Redis query in each request goroutine.
type channelWaitCoordinator struct {
	mu       sync.Mutex
	client   *redis.Client
	entries  []*channelWaitEntry
	busy     map[int]*channelUpstreamGate
	poolBusy map[channelCapacityPool]*channelUpstreamGate
	wake     chan struct{}
	running  bool
	// Cleanup workers retain only generated owner/ticket identities, never a
	// request context, and are bounded independently of the queue length.
	cleanupWorkers atomic.Int32
	nextSequence   int64
	// poolMoveConfirmed lets the scheduler retry the queue head inside the same
	// cycle after a queue migration was acknowledged, instead of waiting for the
	// recovery tick. Callers hold mu when reading or writing it.
	poolMoveConfirmed bool
	// poolMoveEntries remembers exactly which waiters had a queue migration
	// acknowledged in the current dispatch pass so only they are re-dispatched
	// immediately; the rest keep their normal recovery backoff.
	poolMoveEntries []*channelWaitEntry
	// pendingDispatchCleanup holds cleanup requests that could not start a
	// worker when all slots were busy. It is drained before another cleanup
	// is scheduled, so a bounded Redis outage never drops an exact identity.
	cleanupMu              sync.Mutex
	pendingDispatchCleanup []channelWaitDispatchFailure
}

func newChannelWaitCoordinator(client *redis.Client) *channelWaitCoordinator {
	return &channelWaitCoordinator{client: client, busy: make(map[int]*channelUpstreamGate), poolBusy: make(map[channelCapacityPool]*channelUpstreamGate), wake: make(chan struct{}, 1)}
}

// Lock order: localChannelIdle -> localChannelCapacity -> localChannelPools,
// and localChannelIdle -> c.mu for the local coordinator's entries and
// their mutable candidate lists. Queue registration, cancel/remove,
// dispatch and local admission (including the same-pool waiter check) all
// hold localChannelIdle before touching entries or candidates. c.mu remains
// the inner lock: tryLocal runs under it while dispatch holds
// localChannelIdle, so it never takes a second lease or localChannelIdle
// again. A lease release notifies without localChannelIdle; the queue loop
// re-runs once the lock is free.
var localChannelIdle sync.Mutex

var localChannelWait = newChannelWaitCoordinator(nil)
var redisChannelWait = struct {
	sync.Mutex
	coordinator *channelWaitCoordinator
}{}

// detachedChannelWaitCoordinators holds coordinators from direct registration
// that the global shutdown sweep also clears. Entries are added and removed by
// register and remove (or the sweep); the map is keyed by coordinator pointer.
var detachedChannelWaitCoordinators = struct {
	sync.Mutex
	coordinator map[*channelWaitCoordinator]struct{}
}{}

func currentChannelWaitCoordinator() *channelWaitCoordinator {
	if !common.RedisEnabled {
		return localChannelWait
	}
	redisChannelWait.Lock()
	defer redisChannelWait.Unlock()
	if redisChannelWait.coordinator == nil || redisChannelWait.coordinator.client != common.RDB {
		redisChannelWait.coordinator = newChannelWaitCoordinator(common.RDB)
	}
	return redisChannelWait.coordinator
}

func channelWaitQueueKey(channelID int) string {
	return fmt.Sprintf("new-api:channel-wait:channel:%d", channelID)
}
func channelWaitBusyKey(channelID int) string {
	return fmt.Sprintf("new-api:channel-wait:busy:%d", channelID)
}
func channelWaitUserKey(userID int) string {
	return fmt.Sprintf("new-api:channel-wait:user:%d", userID)
}

func channelWaitGrantKey(owner string) string {
	return "new-api:channel-wait:grant:" + owner
}

func NewChannelWaiter(ctx context.Context, userID int) *ChannelWaiter {
	ctx, cancel := context.WithCancel(ctx)
	return &ChannelWaiter{
		ctx: ctx, cancel: cancel, userID: userID,
		duration:    time.Duration(max(1, min(3600, common.GetEnvOrDefault("CHANNEL_WAIT_TIMEOUT_SECONDS", 300)))) * time.Second,
		maxTotal:    max(1, min(10000, common.GetEnvOrDefault("CHANNEL_WAIT_MAX_REQUESTS", 1000))),
		maxUser:     max(1, min(1000, common.GetEnvOrDefault("CHANNEL_WAIT_MAX_PER_USER", 20))),
		coordinator: currentChannelWaitCoordinator(),
	}
}

func (w *ChannelWaiter) Close() {
	if w != nil {
		w.cancel()
	}
}

// Wait registers before rechecking capacity, closing the release-before-park
// window. Calls on the same waiter must be sequential. The lease is already
// counted and must be released even if policy revalidation rejects the grant.
func (w *ChannelWaiter) Wait(ctx context.Context, candidates []ChannelWaitCandidate) (*ChannelWaitGrant, *types.NewAPIError) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.userID <= 0 && !w.internal {
		return nil, types.NewErrorWithStatusCode(errors.New("authenticated user required for channel waiting"), types.ErrorCodeInvalidRequest, http.StatusUnauthorized, types.ErrOptionWithSkipRetry())
	}
	if w.deadline.IsZero() {
		w.deadline = time.Now().Add(w.duration)
	}
	waitCtx, cancel := context.WithDeadline(ctx, w.deadline)
	stop := context.AfterFunc(w.ctx, cancel)
	defer func() { stop(); cancel() }()
	if w.ctx.Err() != nil {
		cancel()
	}
	if waitCtx.Err() != nil {
		return nil, channelWaitContextError(waitCtx)
	}
	if len(candidates) == 0 {
		return nil, types.NewErrorWithStatusCode(errors.New("no eligible channel to wait for"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	seen := make(map[channelCapacityPool]bool, len(candidates))
	for _, candidate := range candidates {
		identity := candidate.poolIdentity()
		if candidate.ChannelID <= 0 || seen[identity] {
			return nil, types.NewErrorWithStatusCode(errors.New("invalid channel wait candidates"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		seen[identity] = true
	}
	if !channelCapacityEnforcementEnabled() {
		candidate := candidates[0]
		var lease *ChannelCapacityLease
		var apiErr *types.NewAPIError
		if candidate.Allocation.EntryID > 0 {
			lease, apiErr = AcquireAllocationChannelCapacity(ctx, candidate.Allocation)
		} else {
			lease, apiErr = AcquireChannelCapacity(ctx, candidate.ChannelID, candidate.Settings)
		}
		if apiErr != nil {
			return nil, apiErr
		}
		return &ChannelWaitGrant{ChannelID: candidate.ChannelID, Lease: lease, Allocation: candidate.Allocation}, nil
	}
	// The request may end earlier than the queue's maximum duration. Redis
	// expiry must use that effective deadline so a crashed gateway cannot leave
	// its already-expired request blocking peers until the longer queue limit.
	deadline, _ := waitCtx.Deadline()
	if w.ticketID == "" {
		w.ticketID = uuid.NewString()
	}
	var entryCancel context.CancelFunc
	waitCtx, entryCancel = context.WithCancel(waitCtx)
	defer entryCancel()
	entry := &channelWaitEntry{id: w.ticketID, sequence: w.sequence, userID: w.userID, ctx: waitCtx, cancel: entryCancel, leaseCtx: ctx, deadline: deadline, candidates: slices.Clone(candidates), result: make(chan channelWaitResult, 1)}
	if w.coordinator.client == nil {
		// Serializes local registration with cancel/remove, dispatch and
		// local admission: entries and their candidate lists are only read or
		// written while localChannelIdle is held. c.mu stays the inner lock.
		localChannelIdle.Lock()
		apiErr := w.coordinator.register(entry, w.maxTotal, w.maxUser)
		localChannelIdle.Unlock()
		if apiErr != nil {
			return nil, apiErr
		}
	} else if apiErr := w.coordinator.register(entry, w.maxTotal, w.maxUser); apiErr != nil {
		return nil, apiErr
	}
	w.sequence = entry.sequence
	defer w.coordinator.remove(entry)
	select {
	case result := <-entry.result:
		if waitCtx.Err() != nil {
			if result.grant != nil {
				result.grant.Lease.Release()
			}
			return nil, channelWaitContextError(waitCtx)
		}
		return result.grant, result.err
	case <-waitCtx.Done():
		// Removal synchronizes with dispatch. A grant that raced cancellation
		// is drained and returned; no slot or upstream probe is leaked.
		w.coordinator.remove(entry)
		select {
		case result := <-entry.result:
			if result.grant != nil {
				result.grant.Lease.Release()
			}
		default:
		}
		return nil, channelWaitContextError(waitCtx)
	}
}

func channelWaitContextError(ctx context.Context) *types.NewAPIError {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout)
	}
	return types.NewErrorWithStatusCode(ctx.Err(), types.ErrorCodeDoRequestFailed, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
}

func (c *channelWaitCoordinator) notify() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// A queue command can cover several channels; report the bounded candidate set
// with the waiting request's correlation rather than the coordinator's context.
func logChannelWaitRedisError(entry *channelWaitEntry, phase channelCapacityPhase, errorClass string) {
	if entry.ctx.Err() != nil {
		return
	}
	for _, candidate := range entry.candidates {
		logChannelCapacityRedisError(entry.ctx, candidate.ChannelID, phase, errorClass)
	}
}

func (c *channelWaitCoordinator) register(entry *channelWaitEntry, maxTotal, maxUser int) *types.NewAPIError {
	if entry.ctx.Err() != nil {
		return channelWaitContextError(entry.ctx)
	}
	if globalChannelWaitShuttingDown.Load() {
		return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	if common.RedisEnabled && c.client == nil {
		logChannelWaitRedisError(entry, channelCapacityQueueRegisterPhase, "coordinator_missing")
		return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	entry.queueMu.Lock()
	if entry.candidateQueues == nil {
		entry.candidateQueues = make([]string, len(entry.candidates))
		for index, candidate := range entry.candidates {
			entry.candidateQueues[index] = candidate.queueKey()
		}
	}
	if c.client != nil && entry.redisQueues == nil {
		entry.redisQueues = append([]string(nil), entry.candidateQueues...)
	}
	entry.queueMu.Unlock()
	if c.client != nil {
		keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitSequenceKey}
		for _, candidate := range entry.candidates {
			keys = append(keys, candidate.queueKey())
		}
		ctx, cancel := context.WithTimeout(entry.ctx, channelCapacityAdmissionTimeout())
		registered, err := channelWaitRegisterScript.Run(ctx, c.client, keys, entry.id, time.Until(entry.deadline).Milliseconds(), maxTotal, maxUser, entry.sequence, channelWaitTicketLeaseTTL.Milliseconds()).Int64()
		cancel()
		if err != nil {
			logChannelWaitRedisError(entry, channelCapacityQueueRegisterPhase, channelCapacityRedisErrorClass(err))
			c.removeRedis(entry)
			return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		}
		if registered == 0 {
			return channelCapacityError(types.ErrorCodeChannelCapacityQueueFull)
		}
		entry.sequence = registered
	}
	c.mu.Lock()
	if entry.ctx.Err() != nil {
		c.mu.Unlock()
		if c.client != nil {
			c.removeRedis(entry)
		}
		return channelWaitContextError(entry.ctx)
	}
	if globalChannelWaitShuttingDown.Load() {
		c.mu.Unlock()
		if c.client != nil {
			c.removeRedis(entry)
		}
		return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	defer c.mu.Unlock()
	if c.client == nil {
		userCount := 0
		for _, pending := range c.entries {
			if pending.userID == entry.userID {
				userCount++
			}
		}
		if len(c.entries) >= maxTotal || userCount >= maxUser {
			return channelCapacityError(types.ErrorCodeChannelCapacityQueueFull)
		}
		if entry.sequence == 0 {
			c.nextSequence++
			entry.sequence = c.nextSequence
		}
	}
	if localChannelWait != c && (c.client == nil || c != currentChannelWaitCoordinatorLocked()) {
		detachedChannelWaitCoordinators.Lock()
		if detachedChannelWaitCoordinators.coordinator == nil {
			detachedChannelWaitCoordinators.coordinator = make(map[*channelWaitCoordinator]struct{})
		}
		detachedChannelWaitCoordinators.coordinator[c] = struct{}{}
		detachedChannelWaitCoordinators.Unlock()
	}
	c.entries = append(c.entries, entry)
	slices.SortStableFunc(c.entries, func(a, b *channelWaitEntry) int {
		if a.sequence < b.sequence {
			return -1
		}
		if a.sequence > b.sequence {
			return 1
		}
		return 0
	})
	if !c.running {
		c.running = true
		go c.run()
	}
	c.notify()
	return nil
}

func (c *channelWaitCoordinator) remove(entry *channelWaitEntry) {
	if c.client == nil {
		localChannelIdle.Lock()
		defer localChannelIdle.Unlock()
	}
	c.mu.Lock()
	index := slices.Index(c.entries, entry)
	if index == -1 {
		c.mu.Unlock()
		return
	}
	c.entries = slices.Delete(c.entries, index, index+1)
	empty := len(c.entries) == 0
	c.mu.Unlock()
	if empty {
		detachedChannelWaitCoordinators.Lock()
		delete(detachedChannelWaitCoordinators.coordinator, c)
		detachedChannelWaitCoordinators.Unlock()
	}
	if c.client != nil {
		c.removeRedis(entry)
	}
	c.notify()
}

func (c *channelWaitCoordinator) removeRedis(entry *channelWaitEntry) {
	ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
	defer cancel()
	// On coordinator failure the server-side expiry remains authoritative.
	_, _ = channelWaitRemoveScript.Run(ctx, c.client, channelWaitEntryKeys(entry), entry.id, channelWaitNotifications).Result()
}

func (c *channelWaitCoordinator) run() {
	var notifications <-chan *redis.Message
	if c.client != nil {
		subscription := c.client.Subscribe(context.Background(), channelWaitNotifications)
		defer subscription.Close()
		notifications = subscription.Channel()
	}
	ticker := time.NewTicker(channelWaitRecoveryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.wake:
		case <-ticker.C:
		case <-notifications:
		}
		c.renewTickets()
		c.mu.Lock()
		var diagnostics []channelWaitDispatchFailure
		if c.client == nil {
			if localChannelIdle.TryLock() {
				diagnostics = c.dispatchLocked(time.Now(), true)
				localChannelIdle.Unlock()
			} else {
				// A concurrent local admission/registration holds localChannelIdle
				// briefly; skip this tick without touching entries or candidates.
				diagnostics = c.dispatchLocked(time.Now(), false)
			}
		} else {
			diagnostics = c.dispatchLocked(time.Now(), true)
		}
		empty := len(c.entries) == 0
		if empty {
			c.running = false
		}
		c.mu.Unlock()
		logChannelWaitDispatchFailures(diagnostics)
		if empty {
			return
		}
	}
}

// renewTickets keeps this node's live Redis queue tickets alive within the
// short ticket lease. One pipeline renews every ticket; the Lua script never
// revives a ticket that was removed or already expired, so a ticket whose
// gateway died still lets the queue head move on within the lease.
func (c *channelWaitCoordinator) renewTickets() {
	if c.client == nil {
		return
	}
	leaseMS := channelWaitTicketLeaseTTL.Milliseconds()
	shutdown := globalChannelWaitShuttingDown.Load()
	c.mu.Lock()
	entries := make([]*channelWaitEntry, 0, len(c.entries))
	for _, entry := range c.entries {
		if entry.ctx.Err() != nil {
			continue
		}
		entries = append(entries, entry)
	}
	c.mu.Unlock()
	if len(entries) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
	defer cancel()
	if shutdown {
		pipe := c.client.Pipeline()
		for _, entry := range entries {
			pipe.Eval(ctx, channelWaitRemoveLua, channelWaitEntryKeys(entry), entry.id, channelWaitNotifications)
		}
		_, _ = pipe.Exec(ctx)
		for _, entry := range entries {
			c.remove(entry)
		}
		return
	}
	pipe := c.client.Pipeline()
	hasCmd := false
	for _, entry := range entries {
		remaining := time.Until(entry.deadline).Milliseconds()
		if remaining <= 0 {
			continue
		}
		pipe.Eval(ctx, channelWaitRenewLua, channelWaitEntryKeys(entry), entry.id, remaining, leaseMS)
		hasCmd = true
	}
	if hasCmd {
		_, _ = pipe.Exec(ctx)
	}
}

// ShutdownChannelWaiters removes this node's queued waiters from both the local
// coordinator and Redis, then wakes peers so a freed queue head is dispatched
// immediately. The server calls it on SIGINT/SIGTERM before http.Server.Shutdown,
// so a rolling restart leaves no ticket that would block the cluster queue.
var globalChannelWaitShuttingDown atomic.Bool

func ShutdownChannelWaiters(ctx context.Context) {
	globalChannelWaitShuttingDown.Store(true)
	defer globalChannelWaitShuttingDown.Store(false)
	shutdownContext, shutdownCancel := context.WithTimeout(ctx, channelWaitShutdownTimeout)
	defer shutdownCancel()
	shutdownErr := channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	// Every queued waiter is delivered a terminal result and its wait context
	// is cancelled, so callers parked on either channel return promptly.
	releaseEntries := func(c *channelWaitCoordinator, entries []*channelWaitEntry) {
		if len(entries) == 0 {
			return
		}
		for _, entry := range entries {
			select {
			case entry.result <- channelWaitResult{err: shutdownErr}:
			default:
			}
			if entry.cancel != nil {
				entry.cancel()
			}
		}
		if c.client != nil {
			pipe := c.client.Pipeline()
			for _, entry := range entries {
				pipe.Eval(shutdownContext, channelWaitRemoveLua, channelWaitEntryKeys(entry), entry.id, channelWaitNotifications)
			}
			_, _ = pipe.Exec(shutdownContext)
		}
	}
	localChannelIdle.Lock()
	localChannelWait.mu.Lock()
	localEntries := append([]*channelWaitEntry(nil), localChannelWait.entries...)
	localChannelWait.entries = nil
	localChannelWait.mu.Unlock()
	localChannelIdle.Unlock()
	releaseEntries(localChannelWait, localEntries)
	localChannelWait.notify()
	// The Redis wait coordinator is keyed by client pointer. Detached test
	// coordinators that registered through the global path are swept too.
	coordinators := []*channelWaitCoordinator{}
	detachedChannelWaitCoordinators.Lock()
	for c := range detachedChannelWaitCoordinators.coordinator {
		coordinators = append(coordinators, c)
	}
	detachedChannelWaitCoordinators.coordinator = nil
	detachedChannelWaitCoordinators.Unlock()
	redisChannelWait.Lock()
	if redisChannelWait.coordinator != nil {
		coordinators = append(coordinators, redisChannelWait.coordinator)
	}
	redisChannelWait.Unlock()
	for _, c := range coordinators {
		c.mu.Lock()
		entries := append([]*channelWaitEntry(nil), c.entries...)
		c.entries = nil
		c.mu.Unlock()
		releaseEntries(c, entries)
		c.notify()
	}
}

func currentChannelWaitCoordinatorLocked() *channelWaitCoordinator {
	return redisChannelWait.coordinator
}

func channelWaitEntryKeys(entry *channelWaitEntry) []string {
	keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID)}
	entry.queueMu.Lock()
	defer entry.queueMu.Unlock()
	if entry.redisQueues != nil {
		return append(keys, entry.redisQueues...)
	}
	for _, candidate := range entry.candidates {
		keys = append(keys, candidate.queueKey())
	}
	return keys
}

func (c *channelWaitCoordinator) dispatchLocked(now time.Time, admitReady bool) []channelWaitDispatchFailure {
	var pending []*channelWaitEntry
	c.poolMoveConfirmed = false
	c.poolMoveEntries = c.poolMoveEntries[:0]
	pending = append(pending, c.dispatchPoolEntriesLocked(now, admitReady)...)
	if c.poolMoveConfirmed {
		// A queue migration was acknowledged during this pass. Run one more
		// pool dispatch now for those waiters: the previously ineligible head
		// can take the migrated pool without waiting for the 1s recovery tick.
		// One extra round is the bound; failed or ambiguous moves keep their
		// retained queue union and the normal recovery backoff.
		c.poolMoveConfirmed = false
		moved := slices.Clone(c.poolMoveEntries)
		c.poolMoveEntries = c.poolMoveEntries[:0]
		remaining := pending[:0]
		for _, entry := range pending {
			if slices.Contains(moved, entry) {
				c.entries = append(c.entries, entry)
				continue
			}
			remaining = append(remaining, entry)
		}
		pending = remaining
		pending = append(pending, c.dispatchPoolEntriesLocked(now, admitReady)...)
	}
	if len(c.poolMoveEntries) > 0 {
		// A confirmed move happened inside the extra round too. Those entries
		// keep their migrated queue membership and ride the normal recovery
		// tick so one dispatch pass stays bounded to two pool rounds.
		c.poolMoveConfirmed = false
		c.poolMoveEntries = c.poolMoveEntries[:0]
	}
	// Pool waiters stay out of the ordinary dispatch: their independent Key
	// limits and queues are enforced only by the pool path, and re-feeding
	// them to the channel-wide scheduler would grant past a full Key pool.
	var diagnostics []channelWaitDispatchFailure
	if len(c.entries) > 0 {
		if c.client != nil {
			diagnostics = c.dispatchRedisLocked()
		} else {
			diagnostics = c.dispatchLocalLocked(now, admitReady)
		}
	}
	if len(pending) > 0 {
		c.entries = append(c.entries, pending...)
	}
	return diagnostics
}

func (c *channelWaitCoordinator) dispatchLocalLocked(now time.Time, admitReady bool) []channelWaitDispatchFailure {
	blocked := make(map[int]bool)
	for i := 0; i < len(c.entries); {
		entry := c.entries[i]
		var grant *ChannelWaitGrant
		var apiErr *types.NewAPIError
		if entry.ctx.Err() != nil {
			apiErr = channelWaitContextError(entry.ctx)
		} else {
			for _, candidate := range entry.candidates {
				if blocked[candidate.ChannelID] {
					continue
				}
				if !admitReady {
					// The dispatch loop could not take localChannelIdle; skip this
					// tick and retry on the next wake or timer without modifying
					// candidates.
					break
				}
				grant = c.tryLocal(entry, candidate, now)
				if grant != nil {
					break
				}
			}
		}
		if grant == nil && apiErr == nil {
			for _, candidate := range entry.candidates {
				blocked[candidate.ChannelID] = true
			}
			i++
			continue
		}
		c.entries = slices.Delete(c.entries, i, i+1)
		entry.result <- channelWaitResult{grant: grant, err: apiErr}
	}
	return nil
}

func (c *channelWaitCoordinator) tryLocal(entry *channelWaitEntry, candidate ChannelWaitCandidate, now time.Time) *ChannelWaitGrant {
	gate := c.busy[candidate.ChannelID]
	if gate != nil && gate.probe == "" && !now.Before(gate.expires) {
		delete(c.busy, candidate.ChannelID)
		gate = nil
	}
	if gate != nil && (gate.probe != "" || now.Before(gate.until)) {
		return nil
	}
	limit := 0
	if candidate.Settings.MaxConcurrentRequests != nil {
		limit = *candidate.Settings.MaxConcurrentRequests
	}
	localChannelCapacity.Lock()
	lease := newChannelCapacityLease(entry.leaseCtx, candidate.ChannelID)
	lease.memoryAdmitted = true
	localChannelPools.Lock()
	if limit > 0 && localChannelPools.poolLimitReachedLocked(candidate.ChannelID, lease.pool, limit) {
		localChannelPools.Unlock()
		localChannelCapacity.Unlock()
		return nil
	}
	// A legacy queue grant is a channel-path attempt: one channel-path slot
	// (the shared pool) and one channel total. Its Key attribution, when the
	// request carries a selected allocation, binds later through
	// AttributeSelectedKey.
	localChannelPools.admitLocked(candidate.ChannelID, nil, nil)
	lease.localDirect = true
	localChannelCapacity.active[candidate.ChannelID]++
	lease.localTotal = true
	localChannelPools.Unlock()
	localChannelCapacity.Unlock()
	lease.waitCoordinator = c
	if gate != nil {
		gate.probe = entry.id
		lease.waitProbeOwner = entry.id
	}
	return &ChannelWaitGrant{ChannelID: candidate.ChannelID, Lease: lease}
}

// ReportChannelUpstreamBusy must only follow a positively classified upstream
// concurrency rejection. Generic HTTP 429, quota, transport errors and arbitrary
// response prose are not queue triggers. Retry-After is bounded to one minute.
func ReportChannelUpstreamBusy(ctx context.Context, channelID int, retryAfter time.Duration) *types.NewAPIError {
	if !channelCapacityEnforcementEnabled() {
		return nil
	}
	c := currentChannelWaitCoordinator()
	lease, _ := ctx.Value(channelCapacityContextKey{}).(*ChannelCapacityLease)
	if lease == nil {
		lease, _ = ctx.Value(channelCapacityUnlimitedKey{}).(*ChannelCapacityLease)
	}
	var pool *channelCapacityPool
	busyKey := channelWaitBusyKey(channelID)
	if lease != nil && lease.pool != nil && lease.channelID == channelID {
		pool = lease.pool
		busyKey = fmt.Sprintf("new-api:channel-wait:pool-busy:%d:%d", pool.channelID, pool.entryID)
	}
	if common.RedisEnabled && c.client == nil {
		logChannelCapacityRedisError(ctx, channelID, channelCapacityBusyReportPhase, "coordinator_missing")
		return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	retryAfter = max(0, min(time.Minute, retryAfter))
	jitter := time.Duration(rand.Int64N(250)) * time.Millisecond
	if c.client != nil {
		commandCtx, cancel := context.WithTimeout(ctx, channelCapacityAdmissionTimeout())
		defer cancel()
		_, err := channelWaitBusyScript.Run(commandCtx, c.client, []string{busyKey}, retryAfter.Milliseconds(), jitter.Milliseconds()).Result()
		if err != nil {
			if ctx.Err() == nil {
				logChannelCapacityRedisError(ctx, channelID, channelCapacityBusyReportPhase, channelCapacityRedisErrorClass(err))
			}
			return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		}
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	gate := c.busy[channelID]
	if pool != nil {
		gate = c.poolBusy[*pool]
	}
	if gate == nil || !now.Before(gate.expires) {
		gate = &channelUpstreamGate{}
		if pool == nil {
			c.busy[channelID] = gate
		} else {
			c.poolBusy[*pool] = gate
		}
	}
	gate.attempts = min(6, gate.attempts+1)
	delay := min(30*time.Second, time.Second<<(gate.attempts-1)) + jitter
	gate.until = now.Add(max(delay, retryAfter))
	gate.expires = now.Add(10 * time.Minute)
	return nil
}

// MarkUpstreamAvailable clears backoff only for this queue-owned probe. An old
// successful request cannot clear a newer request's busy/probe ownership.
func (l *ChannelCapacityLease) MarkUpstreamAvailable() {
	if l == nil || l.waitCoordinator == nil || l.waitProbeOwner == "" {
		return
	}
	l.waitProbeAvailable.Store(true)
	c := l.waitCoordinator
	if c.client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
		defer cancel()
		_, _ = channelWaitProbeScript.Run(ctx, c.client, []string{l.waitBusyRedisKey()}, l.waitProbeOwner, "success", channelWaitNotifications).Result()
		return
	}
	c.mu.Lock()
	if l.pool != nil {
		if gate := c.poolBusy[*l.pool]; gate != nil && gate.probe == l.waitProbeOwner {
			delete(c.poolBusy, *l.pool)
		}
	} else if gate := c.busy[l.channelID]; gate != nil && gate.probe == l.waitProbeOwner {
		delete(c.busy, l.channelID)
	}
	c.mu.Unlock()
}

func (l *ChannelCapacityLease) releaseWaitProbe() {
	if l.waitCoordinator == nil || l.waitProbeOwner == "" {
		return
	}
	c := l.waitCoordinator
	if c.client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
		defer cancel()
		_, _ = channelWaitProbeScript.Run(ctx, c.client, []string{l.waitBusyRedisKey()}, l.waitProbeOwner, "release", channelWaitNotifications).Result()
	} else {
		c.mu.Lock()
		gate := c.busy[l.channelID]
		if l.pool != nil {
			gate = c.poolBusy[*l.pool]
		}
		if gate != nil && gate.probe == l.waitProbeOwner {
			gate.probe = ""
			// Cancellation or an unclassified failure is not evidence of
			// recovery. Avoid an immediate unbounded chain of probes.
			if floor := time.Now().Add(time.Second); gate.until.Before(floor) {
				gate.until = floor
			}
		}
		c.mu.Unlock()
		c.notify()
	}
}

func (c *channelWaitCoordinator) dispatchRedisLocked() []channelWaitDispatchFailure {
	// One pipeline per coordinator sweep, not one round trip per waiter. The
	// individual Lua commands remain atomic across independent gateways.
	ctx, cancel := context.WithTimeout(context.Background(), channelCapacityAdmissionTimeout())
	defer cancel()
	// Waiters are a Redis-only path. Claim this boot before any acquisition so
	// a boot-scoped rejection is a real supersession, not a missing fence.
	claimErr := ensureChannelCapacityNodeClaimed(ctx, c.client)
	pipe := c.client.Pipeline()
	commands := make([]*redis.Cmd, len(c.entries))
	owners := make([]string, len(c.entries))
	for i, entry := range c.entries {
		if entry.ctx.Err() != nil || claimErr != nil {
			continue
		}
		owners[i] = channelCapacityOwner(0)
		keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitGrantKey(owners[i])}
		args := []any{entry.id, owners[i], channelCapacityLeaseTTL.Milliseconds(), channelWaitNotifications}
		for _, candidate := range entry.candidates {
			keys = append(keys, channelWaitQueueKey(candidate.ChannelID), channelCapacityKey(candidate.ChannelID), channelWaitBusyKey(candidate.ChannelID))
			limit := 0
			if candidate.Settings.MaxConcurrentRequests != nil {
				limit = *candidate.Settings.MaxConcurrentRequests
			}
			args = append(args, limit)
		}
		// EVAL avoids a NOSCRIPT cache miss after a Redis restart leaving a
		// whole pipeline unexecuted; no per-waiter recovery round trips.
		commands[i] = pipe.Eval(ctx, channelWaitAcquireLua, keys, args...)
	}
	acquireStarted := time.Now()
	_, _ = pipe.Exec(ctx)
	remaining := make([]*channelWaitEntry, 0, len(c.entries))
	cleanup := c.client.Pipeline()
	var deferred []channelWaitDispatchFailure
	for i, entry := range c.entries {
		failure := channelWaitDispatchFailure{entry: entry, owner: owners[i]}
		var grant *ChannelWaitGrant
		var apiErr *types.NewAPIError
		var result []int64
		var err error
		if eachClaimErr := claimErr; eachClaimErr != nil {
			failure.errorClass = channelCapacityRedisErrorClass(eachClaimErr)
			apiErr = channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		}
		if commands[i] != nil {
			result, err = commands[i].Int64Slice()
		}
		switch {
		case apiErr != nil:
		case commands[i] == nil:
			apiErr = channelWaitContextError(entry.ctx)
		case err != nil || len(result) != 2:
			failure.errorClass = "invalid_response"
			if err != nil {
				failure.errorClass = channelCapacityRedisErrorClass(err)
			}
			// The script can grant an owner, probe and receipt before its reply
			// is lost. Keep cleanup ahead of any blocking diagnostic write.
			apiErr = channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		case result[0] == -1:
			apiErr = channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout)
		case result[0] == 0 && entry.ctx.Err() == nil:
			remaining = append(remaining, entry)
			continue
		case result[0] > 0 && result[0] <= int64(len(entry.candidates)):
			channelID := entry.candidates[int(result[0])-1].ChannelID
			lease := newChannelCapacityLease(entry.leaseCtx, channelID)
			lease.client, lease.key, lease.owner, lease.done = c.client, channelCapacityKey(channelID), owners[i], make(chan struct{})
			lease.leaseExpiry.Store(acquireStarted.Add(channelCapacityLeaseTTL).UnixNano())
			lease.waitCoordinator = c
			if result[1] == 1 {
				lease.waitProbeOwner = lease.owner
				lease.probeExpiry.Store(acquireStarted.Add(channelCapacityLeaseTTL).UnixNano())
			}
			go lease.maintain()
			grant = &ChannelWaitGrant{ChannelID: channelID, Lease: lease}
		default:
			if entry.ctx.Err() != nil {
				apiErr = channelWaitContextError(entry.ctx)
			} else {
				failure.errorClass = "invalid_response"
				apiErr = channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
			}
		}
		if grant == nil {
			keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID)}
			for _, candidate := range entry.candidates {
				keys = append(keys, channelWaitQueueKey(candidate.ChannelID))
			}
			// The acquire script may have committed a pool owner, probe, receipt
			// or queue removal before its reply was lost. Remove only this
			// generated owner through the shared release script, which also drops the
			// node owner index, and never replay admission.
			if err != nil {
				for _, candidate := range entry.candidates {
					member := owners[i]
					if member == "" {
						continue
					}
					cleanup.Eval(context.Background(), channelCapacityReleaseLua, []string{channelCapacityKey(candidate.ChannelID)}, member)
					cleanup.Eval(context.Background(), channelWaitProbeLua, []string{channelWaitBusyKey(candidate.ChannelID)}, member, "release", channelWaitNotifications)
				}
			}
			cleanup.Eval(context.Background(), channelWaitRemoveLua, keys, entry.id, channelWaitNotifications)
		}
		if owners[i] != "" {
			cleanup.Del(context.Background(), channelWaitGrantKey(owners[i]))
		}
		// Delivered grants keep their live owner and probe: only their receipt
		// can be retried. Terminal failures also retain queue-ticket cleanup.
		failure.receiptOnly = grant != nil
		if err != nil && owners[i] != "" {
			// The admission reply was lost, so the receipt key the grant
			// script would have set is also unconfirmed; the retry must
			// delete it explicitly like every other identity.
			failure.cleanup = &poolWaitOwnerCleanup{
				owner:       owners[i],
				receiptKeys: []string{channelWaitGrantKey(owners[i])},
			}
			for _, candidate := range entry.candidates {
				// The ordinary channel script writes owner (no entry suffix)
				// to the channel total key and uses the channel busy key. The
				// candidate allocation is empty here, so the channel id must
				// come from the candidate itself, not from Allocation.
				failure.cleanup.members = append(failure.cleanup.members, poolWaitOwnerMember{
					channelID: candidate.ChannelID,
					entryID:   0,
					busyKey:   channelWaitBusyKey(candidate.ChannelID),
				})
			}
		}
		if failure.errorClass != "" && entry.ctx.Err() == nil {
			// Returning the terminal result cancels the wait context. Retain
			// only safe correlation so that cancellation cannot erase a real
			// coordinator failure before its deferred diagnostic is written.
			failure.diagnosticCtx = channelCapacityDiagnosticContext(entry.ctx)
		}
		deferred = append(deferred, failure)
		entry.result <- channelWaitResult{grant: grant, err: apiErr}
	}
	c.entries = remaining
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
	defer cleanupCancel()
	_, cleanupErr := cleanup.Exec(cleanupCtx)
	var diagnostics []channelWaitDispatchFailure
	for _, failure := range deferred {
		if cleanupErr != nil {
			// Always retain the exact original identities for a bounded retry,
			// including a legacy channel grant whose cleanup is custom, and
			// the original waiting ticket so a grant that never committed does
			// not leave the head of the queue behind.
			if failure.receiptOnly {
				// A delivered lease keeps its live owner and probe; only the
				// receipt is retried. Keep cleanup nil so the worker uses the
				// receipt-only DEL branch instead of the empty clear no-op.
				failure.cleanup = nil
			} else {
				if failure.cleanup == nil {
					failure.cleanup = &poolWaitOwnerCleanup{owner: failure.owner, receiptKeys: []string{channelWaitGrantKey(failure.owner)}}
				}
				failure.ticketKeys = failureTicketKeys(failure)
				failure.ticketID = failure.entry.id
			}
			c.scheduleDispatchCleanup(failure)
		}
		if failure.diagnosticCtx != nil {
			diagnostics = append(diagnostics, failure)
		}
	}
	// The caller logs this sweep only after releasing coordinator.mu. Cleanup
	// and waiter results never depend on the diagnostic writer making progress.
	return diagnostics
}

// channelWaitDispatchFailure retains one terminal dispatch's cleanup identity
// and optional diagnostic until its shared cleanup pipeline has completed.
// Retry workers copy only the identity, not the entry's request context.
type channelWaitDispatchFailure struct {
	entry         *channelWaitEntry
	owner         string
	errorClass    string
	diagnosticCtx context.Context
	receiptOnly   bool
	cleanup       *poolWaitOwnerCleanup
	deadline      time.Time
	ticketKeys    []string
	ticketID      string
}

// failureTicketKeys captures the original queue-ticket keys for a retry, so a
// grant script that never committed still has its head ticket removed by the
// bounded cleanup worker.
func failureTicketKeys(failure channelWaitDispatchFailure) []string {
	if failure.entry == nil || failure.receiptOnly {
		return nil
	}
	keys := []string{channelWaitGlobalKey, channelWaitUserKey(failure.entry.userID)}
	for _, candidate := range failure.entry.candidates {
		keys = append(keys, channelWaitQueueKey(candidate.ChannelID))
	}
	return keys
}

func logChannelWaitDispatchFailures(failures []channelWaitDispatchFailure) {
	for _, failure := range failures {
		for _, candidate := range failure.entry.candidates {
			logChannelCapacityRedisError(failure.diagnosticCtx, candidate.ChannelID, channelCapacityQueueAcquirePhase, failure.errorClass)
		}
	}
}

// clearQueuedDispatch removes only this ticket and generated owner. Attempt
// every independent removal even when an earlier command fails; none of these
// idempotent commands can release another owner's slot or probe.
func clearQueuedDispatch(ctx context.Context, client *redis.Client, keys []string, channelIDs []int, ticketID, owner string) error {
	var firstErr error
	if _, err := client.Eval(ctx, channelWaitRemoveLua, keys, ticketID, channelWaitNotifications).Result(); err != nil {
		firstErr = err
	}
	if err := client.Del(ctx, channelWaitGrantKey(owner)).Err(); err != nil && firstErr == nil {
		firstErr = err
	}
	if owner == "" {
		return firstErr
	}
	for _, channelID := range channelIDs {
		if err := channelCapacityReleaseScript.Run(ctx, client, []string{channelCapacityKey(channelID)}, owner).Err(); err != nil && firstErr == nil {
			firstErr = err
		}
		if _, err := channelWaitProbeScript.Run(ctx, client, []string{channelWaitBusyKey(channelID)}, owner, "release", channelWaitNotifications).Result(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

const channelWaitDispatchCleanupWorkers = 8
const channelWaitDispatchCleanupRetry = time.Second
const channelWaitDispatchCleanupQueueLimit = 4096

// scheduleDispatchCleanup retries an unconfirmed removal for at most one lease
// TTL. Admission is never replayed. Worker parallelism stays bounded by
// channelWaitDispatchCleanupWorkers; when every slot is busy, the request is
// queued in coordinator state and started as soon as a worker finishes, so a
// short Redis outage cannot drop its exact identities.
func (c *channelWaitCoordinator) scheduleDispatchCleanup(failure channelWaitDispatchFailure) bool {
	if c.client == nil {
		return false
	}
	if failure.deadline.IsZero() {
		// Pin the retry budget at enqueue time so the queue-limit pruning can
		// tell a still-live cleanup from an expired one.
		failure.deadline = time.Now().Add(channelCapacityLeaseTTL)
	}
	if c.cleanupWorkers.Add(1) > channelWaitDispatchCleanupWorkers {
		c.cleanupWorkers.Add(-1)
		c.retainDispatchCleanup(failure)
		c.drainPendingDispatchCleanup()
		return true
	}
	c.startDispatchCleanup(failure)
	c.drainPendingDispatchCleanup()
	return true
}

// retainDispatchCleanup keeps an exact cleanup request that could not start a
// worker yet. A completed request is merged with the same owner instead of
// spawning another identity. The bounded queue preserves FIFO order; a large
// overrun past the lease TTL is dropped only after its owner has expired on
// Redis, and no admission is ever replayed.
func (c *channelWaitCoordinator) retainDispatchCleanup(failure channelWaitDispatchFailure) {
	if failure.deadline.IsZero() {
		failure.deadline = time.Now().Add(channelCapacityLeaseTTL)
	}
	c.cleanupMu.Lock()
	defer c.cleanupMu.Unlock()
	for i := range c.pendingDispatchCleanup {
		pending := &c.pendingDispatchCleanup[i]
		if sameDispatchCleanup(*pending, failure) {
			if failure.deadline.After(pending.deadline) {
				pending.deadline = failure.deadline
			}
			return
		}
	}
	if len(c.pendingDispatchCleanup) >= channelWaitDispatchCleanupQueueLimit {
		deadline := time.Now()
		kept := c.pendingDispatchCleanup[:0]
		for _, pending := range c.pendingDispatchCleanup {
			if pending.deadline.After(deadline) {
				kept = append(kept, pending)
			}
		}
		c.pendingDispatchCleanup = kept
		if len(c.pendingDispatchCleanup) >= channelWaitDispatchCleanupQueueLimit {
			return
		}
	}
	c.pendingDispatchCleanup = append(c.pendingDispatchCleanup, failure)
}

func sameDispatchCleanup(a, b channelWaitDispatchFailure) bool {
	aOwner := a.owner
	if a.cleanup != nil {
		aOwner = a.cleanup.owner
	}
	bOwner := b.owner
	if b.cleanup != nil {
		bOwner = b.cleanup.owner
	}
	if aOwner == "" || aOwner != bOwner || a.receiptOnly != b.receiptOnly {
		return false
	}
	if a.cleanup != nil && b.cleanup != nil {
		return slices.Equal(a.cleanup.receiptKeys, b.cleanup.receiptKeys) &&
			slices.Equal(a.cleanup.members, b.cleanup.members) &&
			slices.Equal(a.ticketKeys, b.ticketKeys) && a.ticketID == b.ticketID
	}
	return a.cleanup == nil && b.cleanup == nil &&
		(a.entry == nil) == (b.entry == nil)
}

// drainPendingDispatchCleanup starts queued retries in FIFO order while worker
// slots are free, waking waiters for the attempt itself rather than leaving a
// deferred record behind.
func (c *channelWaitCoordinator) drainPendingDispatchCleanup() {
	for {
		if c.cleanupWorkers.Load() >= channelWaitDispatchCleanupWorkers {
			return
		}
		c.cleanupMu.Lock()
		if len(c.pendingDispatchCleanup) == 0 {
			c.cleanupMu.Unlock()
			return
		}
		next := c.pendingDispatchCleanup[0]
		c.pendingDispatchCleanup = append(c.pendingDispatchCleanup[:0], c.pendingDispatchCleanup[1:]...)
		c.cleanupMu.Unlock()
		if !next.deadline.IsZero() && !next.deadline.After(time.Now()) {
			continue
		}
		if c.cleanupWorkers.Add(1) > channelWaitDispatchCleanupWorkers {
			c.cleanupWorkers.Add(-1)
			c.retainDispatchCleanupFront(next)
			return
		}
		c.startDispatchCleanup(next)
	}
}

func (c *channelWaitCoordinator) retainDispatchCleanupFront(failure channelWaitDispatchFailure) {
	c.cleanupMu.Lock()
	defer c.cleanupMu.Unlock()
	c.pendingDispatchCleanup = append([]channelWaitDispatchFailure{failure}, c.pendingDispatchCleanup...)
}

func (c *channelWaitCoordinator) startDispatchCleanup(failure channelWaitDispatchFailure) {
	client, owner, receiptOnly := c.client, failure.owner, failure.receiptOnly
	if failure.cleanup != nil {
		owner = failure.cleanup.owner
	}
	// Events only snapshot the plain identities; no request context or entry
	// pointer is retained by the worker.
	keys := []string{channelWaitGlobalKey}
	var ticketID string
	var channelIDs []int
	if failure.entry != nil {
		ticketID = failure.entry.id
		keys = append(keys, channelWaitUserKey(failure.entry.userID))
		if !receiptOnly {
			for _, candidate := range failure.entry.candidates {
				channelIDs = append(channelIDs, candidate.ChannelID)
				keys = append(keys, channelWaitQueueKey(candidate.ChannelID))
			}
		}
	}
	if failure.ticketID != "" {
		ticketID = failure.ticketID
	}
	if len(failure.ticketKeys) > 0 {
		keys = append([]string(nil), failure.ticketKeys...)
	}
	deadline := failure.deadline
	if deadline.IsZero() {
		deadline = time.Now().Add(channelCapacityLeaseTTL)
	}
	go func() {
		defer func() {
			c.cleanupWorkers.Add(-1)
			c.drainPendingDispatchCleanup()
		}()
		for {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), min(channelCapacityRedisTimeout, remaining))
			var err error
			switch {
			case failure.cleanup != nil && !receiptOnly:
				err = failure.cleanup.clearWithTicket(ctx, client, keys, ticketID)
			case failure.cleanup != nil:
				err = failure.cleanup.clear(ctx, client)
			case receiptOnly:
				err = client.Del(ctx, channelWaitGrantKey(owner)).Err()
			default:
				err = clearQueuedDispatch(ctx, client, keys, channelIDs, ticketID, owner)
			}
			cancel()
			if err == nil {
				return
			}
			remaining = time.Until(deadline)
			if remaining <= 0 {
				return
			}
			timer := time.NewTimer(min(channelWaitDispatchCleanupRetry, remaining))
			<-timer.C
		}
	}()
}

// Called with localChannelIdle held, before the ordinary local admission
// counter lock. A newcomer cannot consume a slot promised to existing waiters.
func localChannelHasWaiters(channelID int) bool {
	for _, entry := range localChannelWait.entries {
		if entry.ctx.Err() == nil && slices.ContainsFunc(entry.candidates, func(candidate ChannelWaitCandidate) bool { return candidate.ChannelID == channelID }) {
			return true
		}
	}
	return false
}

var channelWaitRegisterScript = redis.NewScript(`
local clock = redis.call('TIME')
local now = clock[1]*1000 + math.floor(clock[2]/1000)
local ttl = tonumber(ARGV[2])
-- A successful registration whose reply was lost keeps its original deadline
-- and FIFO position, even when that registration filled the queue.
local expiry = redis.call('ZSCORE',KEYS[1],ARGV[1])
if expiry and tonumber(expiry)>now then
  local userExpiry = redis.call('ZSCORE',KEYS[2],ARGV[1])
  if not userExpiry or tonumber(userExpiry)<=now then return 0 end
  for i=4,#KEYS do
    if not redis.call('ZSCORE',KEYS[i],ARGV[1]) then return 0 end
  end
  if ARGV[5] then return tonumber(redis.call('ZSCORE',KEYS[4],ARGV[1])) end
  return 1
end
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now)
if ttl <= 0 or redis.call('ZCARD',KEYS[1]) >= tonumber(ARGV[3]) or redis.call('ZCARD',KEYS[2]) >= tonumber(ARGV[4]) then return 0 end
local seq = tonumber(ARGV[5]) or 0
if seq<=0 then seq=redis.call('INCR', KEYS[3]) end
local function retain(key)
  if redis.call('PTTL',key)<ttl+60000 then redis.call('PEXPIRE',key,ttl+60000) end
end
local leaseTTL = ttl
if ARGV[6] and tonumber(ARGV[6])>0 and tonumber(ARGV[6])<leaseTTL then leaseTTL = tonumber(ARGV[6]) end
-- The ticket ZSET member expires with the short heartbeat lease, while the
-- per-channel queue key retains only the FIFO ordering. A gateway that dies
-- without renewing therefore frees the head within the lease, not the full
-- wait deadline.
redis.call('ZADD', KEYS[1], now+leaseTTL, ARGV[1])
redis.call('ZADD', KEYS[2], now+leaseTTL, ARGV[1])
for i=4,#KEYS do redis.call('ZADD',KEYS[i],seq,ARGV[1]); retain(KEYS[i]) end
retain(KEYS[1]); retain(KEYS[2])
if ARGV[5] then return seq end
return 1
`)

// channelWaitRenewLua extends one live ticket's short lease within its
// remaining deadline. It never revives a removed or already expired ticket.
const channelWaitRenewLua = `
local clock = redis.call('TIME')
local now = clock[1]*1000 + math.floor(clock[2]/1000)
local expiry = tonumber(redis.call('ZSCORE',KEYS[1],ARGV[1]) or '0')
if expiry<=now then return 0 end
local remaining = tonumber(ARGV[2])
if remaining<=0 then return 0 end
local lease = tonumber(ARGV[3])
local extend = lease
if remaining<lease then extend = remaining end
local newExpiry = now+extend
local retain = extend+60000
if newExpiry>expiry then
  redis.call('ZADD',KEYS[1],newExpiry,ARGV[1])
end
if redis.call('PTTL',KEYS[1])<retain then redis.call('PEXPIRE',KEYS[1],retain) end
if redis.call('ZSCORE',KEYS[2],ARGV[1]) then
  if newExpiry>expiry then
    redis.call('ZADD',KEYS[2],newExpiry,ARGV[1])
  end
  if redis.call('PTTL',KEYS[2])<retain then redis.call('PEXPIRE',KEYS[2],retain) end
end
for i=3,#KEYS do
  if redis.call('PTTL',KEYS[i])<retain then redis.call('PEXPIRE',KEYS[i],retain) end
end
return 1
`

const channelWaitRemoveLua = `
for i=1,#KEYS do redis.call('ZREM',KEYS[i],ARGV[1]) end
redis.call('PUBLISH',ARGV[2],'release')
return 1
`

var channelWaitRemoveScript = redis.NewScript(channelWaitRemoveLua)

const channelWaitAcquireLua = channelCapacityOwnerLua + `
local clock = redis.call('TIME')
local now = clock[1]*1000 + math.floor(clock[2]/1000)
if not capacityAllowed(ARGV[2]) then return {-2,0} end
-- Pipeline retries may repeat a grant after its queue ticket was removed.
-- The receipt only confirms that same live owner; it never renews ownership.
local receipt = redis.call('HMGET',KEYS[3],'owner','index','probe')
if receipt[1] then
  local index = tonumber(receipt[2])
  local probe = tonumber(receipt[3])
  if receipt[1]~=ARGV[2] or not index or index<1 or index>(#KEYS-3)/3 or (probe~=0 and probe~=1) then return {-2,0} end
  local i = 4+(index-1)*3
  local ownedUntil = redis.call('ZSCORE',KEYS[i+1],ARGV[2])
  if not ownedUntil or tonumber(ownedUntil)<=now then return {-2,0} end
  if probe==1 then
    local gate = redis.call('HMGET',KEYS[i+2],'probe','probe_until')
    if gate[1]~=ARGV[2] or (tonumber(gate[2]) or 0)<=now then return {-2,0} end
  end
  return {index,probe}
end
local expiry = redis.call('ZSCORE',KEYS[1],ARGV[1])
if not expiry or tonumber(expiry)<=now then return {-1,0} end
for i=4,#KEYS,3 do
  local head = redis.call('ZRANGE',KEYS[i],0,0)[1]
  while head do
    local alive = redis.call('ZSCORE',KEYS[1],head)
    if alive and tonumber(alive)>now then break end
    redis.call('ZREM',KEYS[i],head)
    head = redis.call('ZRANGE',KEYS[i],0,0)[1]
  end
  if head == ARGV[1] then
    local gate = redis.call('HMGET',KEYS[i+2],'until','probe_until')
    local busyUntil = tonumber(gate[1]) or 0
    local probeUntil = tonumber(gate[2]) or 0
    capacityReap(KEYS[i+1],now)
    local index = (i-4)/3+1
    local limit = tonumber(ARGV[index+4])
    if now>=busyUntil and now>=probeUntil and (limit<=0 or redis.call('ZCOUNT',KEYS[i+1],'('..now,'+inf')<limit) then
      capacityAdd(KEYS[i+1],ARGV[2],now+tonumber(ARGV[3]),ARGV[3])
      local probe = 0
      if gate[1] then
        redis.call('HSET',KEYS[i+2],'probe',ARGV[2],'probe_until',now+tonumber(ARGV[3]))
        redis.call('PEXPIRE',KEYS[i+2],600000)
        probe=1
      end
      redis.call('HSET',KEYS[3],'owner',ARGV[2],'index',index,'probe',probe)
      redis.call('PEXPIRE',KEYS[3],ARGV[3])
      redis.call('ZREM',KEYS[1],ARGV[1]); redis.call('ZREM',KEYS[2],ARGV[1])
      for j=4,#KEYS,3 do redis.call('ZREM',KEYS[j],ARGV[1]) end
      redis.call('PUBLISH',ARGV[4],'grant')
      return {index,probe}
    end
  end
end
return {0,0}
`

var channelWaitBusyScript = redis.NewScript(`
local clock = redis.call('TIME')
local now = clock[1]*1000 + math.floor(clock[2]/1000)
local attempts = math.min(6,redis.call('HINCRBY',KEYS[1],'attempts',1))
local delay = math.max(tonumber(ARGV[1]), math.min(30000,1000*2^(attempts-1))+tonumber(ARGV[2]))
redis.call('HSET',KEYS[1],'until',now+delay)
redis.call('PEXPIRE',KEYS[1],600000)
return 1
`)

const channelWaitProbeLua = `
if redis.call('HGET',KEYS[1],'probe') ~= ARGV[1] then return 0 end
if ARGV[2]=='success' then redis.call('DEL',KEYS[1]) else
  local clock = redis.call('TIME')
  local now = clock[1]*1000 + math.floor(clock[2]/1000)
  local untilAt = tonumber(redis.call('HGET',KEYS[1],'until')) or 0
  redis.call('HSET',KEYS[1],'until',math.max(untilAt,now+1000))
  redis.call('HDEL',KEYS[1],'probe','probe_until')
end
redis.call('PUBLISH',ARGV[3],'probe')
return 1
`

var channelWaitProbeScript = redis.NewScript(channelWaitProbeLua)

var channelWaitProbeRenewScript = redis.NewScript(`
if redis.call('HGET',KEYS[1],'probe') ~= ARGV[1] then return 0 end
local clock = redis.call('TIME')
local now = clock[1]*1000 + math.floor(clock[2]/1000)
local expiry = tonumber(redis.call('HGET',KEYS[1],'probe_until')) or 0
if expiry <= now then return 0 end
redis.call('HSET',KEYS[1],'probe_until',now+tonumber(ARGV[2]))
redis.call('PEXPIRE',KEYS[1],600000)
return 1
`)

// ParseChannelRetryAfter accepts the HTTP delta-seconds and date forms. It is a
// scheduling hint only; even a huge provider value cannot extend the request's
// fixed waiting deadline or delay one probe by more than one minute.
func ParseChannelRetryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Duration(max(0, min(60, seconds))) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, min(time.Minute, at.Sub(now)))
	}
	return 0
}
