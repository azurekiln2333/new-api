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
	channelWaitGlobalKey        = "new-api:capacity:{leases}:wait:active"
	channelWaitSequenceKey      = "new-api:capacity:{leases}:wait:sequence"
	channelWaitNotifications    = "new-api:capacity:{leases}:wake"
	channelWaitRecoveryInterval = time.Second
	channelWaitCandidateBatch   = 256
)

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
	ctx           context.Context
	cancel        context.CancelFunc
	userID        int
	internal      bool
	mu            sync.Mutex
	deadline      time.Time
	duration      time.Duration
	maxTotal      int
	maxUser       int
	coordinator   *channelWaitCoordinator
	ticketID      string
	sequence      int64
	redisDeadline int64
}

type channelWaitResult struct {
	grant *ChannelWaitGrant
	err   *types.NewAPIError
}

type channelWaitEntry struct {
	id                string
	userID            int
	ctx               context.Context
	leaseCtx          context.Context
	deadline          time.Time
	candidates        []ChannelWaitCandidate
	result            chan channelWaitResult
	sequence          int64
	redisDeadline     int64
	candidateOffset   int
	queueKeys         []string
	previousQueueKeys []string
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
}

func newChannelWaitCoordinator(client *redis.Client) *channelWaitCoordinator {
	return &channelWaitCoordinator{client: client, busy: make(map[int]*channelUpstreamGate), poolBusy: make(map[channelCapacityPool]*channelUpstreamGate), wake: make(chan struct{}, 1)}
}

var localChannelWait = newChannelWaitCoordinator(nil)
var redisChannelWait = struct {
	sync.Mutex
	coordinator *channelWaitCoordinator
}{}

func currentChannelWaitCoordinator() *channelWaitCoordinator {
	redisChannelWait.Lock()
	defer redisChannelWait.Unlock()
	if redisChannelWait.coordinator == nil || redisChannelWait.coordinator.client != common.RDB {
		redisChannelWait.coordinator = newChannelWaitCoordinator(common.RDB)
	}
	return redisChannelWait.coordinator
}

func channelWaitQueueKey(channelID int) string {
	return channelPoolQueueKey(channelID, 0)
}
func channelWaitBusyKey(channelID int) string {
	return fmt.Sprintf("new-api:capacity:{leases}:busy:%d:0", channelID)
}
func channelWaitUserKey(userID int) string {
	return fmt.Sprintf("new-api:capacity:{leases}:wait:user:%d", userID)
}

func channelWaitGrantKey(owner string) string {
	return "new-api:capacity:{leases}:wait:grant:" + owner
}

func channelWaitTicketKey(ticketID string) string {
	return "new-api:capacity:{leases}:wait:ticket:" + ticketID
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
	if !channelCapacityEnforcementEnabled() {
		for _, candidate := range candidates {
			var lease *ChannelCapacityLease
			var apiErr *types.NewAPIError
			if candidate.Allocation.EntryID > 0 {
				lease, apiErr = AcquireAllocationChannelCapacity(ctx, candidate.Allocation)
			} else {
				lease, apiErr = AcquireChannelCapacity(ctx, candidate.ChannelID, candidate.Settings)
			}
			if apiErr == nil {
				return &ChannelWaitGrant{ChannelID: candidate.ChannelID, Lease: lease, Allocation: candidate.Allocation}, nil
			}
			if !IsChannelCapacityError(apiErr) {
				return nil, apiErr
			}
		}
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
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
	// Each parking episode gets a fresh cleanup identity. Preserve request FIFO
	// age/deadline, but a delayed removal of an earlier stale ticket must never
	// delete the revalidated registration that follows it.
	w.ticketID = uuid.NewString()
	entry := &channelWaitEntry{id: w.ticketID, sequence: w.sequence, redisDeadline: w.redisDeadline, userID: w.userID, ctx: waitCtx, leaseCtx: ctx, deadline: deadline, candidates: slices.Clone(candidates), result: make(chan channelWaitResult, 1)}
	if apiErr := w.coordinator.register(entry, w.maxTotal, w.maxUser); apiErr != nil {
		return nil, apiErr
	}
	w.sequence, w.redisDeadline = entry.sequence, entry.redisDeadline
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

// notifyChannelWaitRelease wakes the dispatcher in this process after a lease
// was returned. The Redis publish already covers other nodes; a local waiter
// must not depend on the recovery tick to see the freed slot.
func notifyChannelWaitRelease(client *redis.Client) {
	redisChannelWait.Lock()
	coordinator := redisChannelWait.coordinator
	redisChannelWait.Unlock()
	if coordinator != nil && coordinator.client == client {
		coordinator.notify()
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
	if c.client == nil {
		logChannelWaitRedisError(entry, channelCapacityQueueRegisterPhase, "coordinator_missing")
		return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	keys := []string{channelWaitGlobalKey, channelWaitUserKey(entry.userID), channelWaitSequenceKey, channelWaitTicketKey(entry.id)}
	entry.queueKeys = nil
	for _, candidate := range entry.candidates {
		key := candidate.queueKey()
		if !slices.Contains(entry.queueKeys, key) {
			entry.queueKeys = append(entry.queueKeys, key)
		}
	}
	if selection, ok := entry.leaseCtx.Value(accountCapacitySelectionKey{}).(accountCapacitySelection); ok {
		if selection.invalid || selection.id <= 0 {
			return types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
		}
		entry.queueKeys = append(entry.queueKeys, channelAccountQueueKey(selection.id))
	}
	keys = append(keys, entry.queueKeys...)
	ctx, cancel := context.WithTimeout(entry.ctx, channelCapacityAdmissionTimeout())
	registered, err := channelWaitRegisterScript.Run(ctx, c.client, keys, entry.id, time.Until(entry.deadline).Milliseconds(), maxTotal, maxUser, entry.sequence, channelCapacityLeaseTTL.Milliseconds(), entry.redisDeadline).Int64Slice()
	cancel()
	if err != nil || len(registered) != 2 {
		logChannelWaitRedisError(entry, channelCapacityQueueRegisterPhase, channelCapacityRedisErrorClass(err))
		c.removeRedis(entry)
		return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	if registered[0] < 0 {
		c.removeRedis(entry)
		return channelCapacityError(types.ErrorCodeChannelCapacityWaitTimeout)
	}
	if registered[0] == 0 {
		return channelCapacityError(types.ErrorCodeChannelCapacityQueueFull)
	}
	entry.sequence, entry.redisDeadline = registered[0], registered[1]
	c.mu.Lock()
	if entry.ctx.Err() != nil {
		c.mu.Unlock()
		if c.client != nil {
			c.removeRedis(entry)
		}
		return channelWaitContextError(entry.ctx)
	}
	defer c.mu.Unlock()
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
	c.mu.Lock()
	index := slices.Index(c.entries, entry)
	if index == -1 {
		c.mu.Unlock()
		return
	}
	c.entries = slices.Delete(c.entries, index, index+1)
	c.mu.Unlock()
	if c.client != nil {
		c.removeRedis(entry)
	}
	c.notify()
}

func (c *channelWaitCoordinator) removeRedis(entry *channelWaitEntry) {
	keys := append([]string{channelWaitGlobalKey, channelWaitUserKey(entry.userID)}, entry.queueKeys...)
	keys = append(keys, entry.previousQueueKeys...)
	keys = append(keys, channelWaitTicketKey(entry.id))
	ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
	defer cancel()
	// On coordinator failure the server-side expiry remains authoritative.
	_, _ = channelWaitRemoveScript.Run(ctx, c.client, keys, entry.id, channelWaitNotifications).Result()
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
		c.mu.Lock()
		diagnostics := c.dispatchLocked(time.Now())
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

func (c *channelWaitCoordinator) dispatchLocked(_ time.Time) []channelWaitDispatchFailure {
	if len(c.entries) == 0 {
		return nil
	}
	return c.dispatchRedisLocked()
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
	busyKey := channelWaitBusyKey(channelID)
	if lease != nil && lease.pool != nil && lease.channelID == channelID {
		busyKey = fmt.Sprintf("new-api:capacity:{leases}:busy:%d:%d", lease.pool.channelID, lease.pool.entryID)
	}
	if c.client == nil {
		logChannelCapacityRedisError(ctx, channelID, channelCapacityBusyReportPhase, "coordinator_missing")
		return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	retryAfter = max(0, min(channelCapacityLeaseTTL, retryAfter))
	jitter := time.Duration(rand.Int64N(250)) * time.Millisecond
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityAdmissionTimeout())
	defer cancel()
	_, err := channelWaitBusyScript.Run(commandCtx, c.client, []string{busyKey}, retryAfter.Milliseconds(), jitter.Milliseconds(), channelCapacityLeaseTTL.Milliseconds()).Result()
	if err != nil {
		logChannelCapacityRedisError(ctx, channelID, channelCapacityBusyReportPhase, channelCapacityRedisErrorClass(err))
		return channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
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
	if c.client == nil {
		for _, entry := range c.entries {
			entry.result <- channelWaitResult{err: channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)}
		}
		c.entries = nil
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), channelCapacityAdmissionTimeout())
	defer cancel()
	pipe := c.client.Pipeline()
	attempts := make([]*channelPoolWaitAttempt, len(c.entries))
	for index, entry := range c.entries {
		if entry.ctx.Err() != nil {
			continue
		}
		attempts[index] = c.prepareRedisPoolWait(entry, pipe, ctx)
	}
	_, _ = pipe.Exec(ctx)
	remaining := make([]*channelWaitEntry, 0, len(c.entries))
	cleanup := c.client.Pipeline()
	var deferred []channelWaitDispatchFailure
	for index, entry := range c.entries {
		attempt := attempts[index]
		var grant *ChannelWaitGrant
		var apiErr *types.NewAPIError
		if entry.ctx.Err() != nil {
			apiErr = channelWaitContextError(entry.ctx)
		} else {
			grant, apiErr = c.finishRedisPoolWait(entry, attempt)
		}
		if grant == nil && apiErr == nil {
			remaining = append(remaining, entry)
			continue
		}
		// A metadata-only receipt cleanup must also remove all candidate queue
		// memberships, including alternatives outside this bounded grant batch.
		failure := channelWaitDispatchFailure{entry: entry, receiptOnly: grant != nil}
		if attempt != nil {
			failure.owner = attempt.owner
			for _, reserved := range attempt.reservations {
				failure.members = append(failure.members, reserved.member)
				busyKey := ChannelWaitCandidate{ChannelID: reserved.pool.channelID, Allocation: reserved.allocation}.busyKey()
				failure.busyKeys = append(failure.busyKeys, busyKey)
				if grant == nil {
					cleanup.ZRem(ctx, channelCapacityOwnersKey, reserved.member)
					cleanup.Eval(ctx, channelWaitProbeLua, []string{busyKey}, reserved.member, "release", channelWaitNotifications)
				}
			}
			cleanup.Del(ctx, channelWaitGrantKey(attempt.owner))
		}
		keys := append([]string{channelWaitGlobalKey, channelWaitUserKey(entry.userID)}, entry.queueKeys...)
		keys = append(keys, entry.previousQueueKeys...)
		keys = append(keys, channelWaitTicketKey(entry.id))
		cleanup.Eval(ctx, channelWaitRemoveLua, keys, entry.id, channelWaitNotifications)
		if apiErr != nil && apiErr.GetErrorCode() == types.ErrorCodeChannelCapacityUnavailable && entry.ctx.Err() == nil {
			failure.errorClass = "queue_coordination"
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
			c.scheduleDispatchCleanup(failure)
		}
		if failure.diagnosticCtx != nil {
			diagnostics = append(diagnostics, failure)
		}
	}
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
	members       []string
	busyKeys      []string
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
	keys = append(slices.Clone(keys), channelWaitTicketKey(ticketID))
	if _, err := client.Eval(ctx, channelWaitRemoveLua, keys, ticketID, channelWaitNotifications).Result(); err != nil {
		firstErr = err
	}
	if owner == "" {
		return firstErr
	}
	if err := client.Del(ctx, channelWaitGrantKey(owner)).Err(); err != nil && firstErr == nil {
		firstErr = err
	}
	for _, channelID := range channelIDs {
		if err := client.ZRem(ctx, channelCapacityKey(channelID), owner).Err(); err != nil && firstErr == nil {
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

// scheduleDispatchCleanup retries an unconfirmed removal for at most one lease
// TTL. Admission is never replayed. If the bounded worker slots are occupied,
// Redis expiry still bounds the abandoned owner, probe and receipt.
func (c *channelWaitCoordinator) scheduleDispatchCleanup(failure channelWaitDispatchFailure) {
	if c.client == nil {
		return
	}
	if c.cleanupWorkers.Add(1) > channelWaitDispatchCleanupWorkers {
		c.cleanupWorkers.Add(-1)
		return
	}
	client, owner, receiptOnly := c.client, failure.owner, failure.receiptOnly
	ticketID := failure.entry.id
	keys := append([]string{channelWaitGlobalKey, channelWaitUserKey(failure.entry.userID)}, failure.entry.queueKeys...)
	keys = append(keys, failure.entry.previousQueueKeys...)
	keys = append(keys, channelWaitTicketKey(ticketID))
	members, busyKeys := slices.Clone(failure.members), slices.Clone(failure.busyKeys)
	deadline := time.Now().Add(channelCapacityLeaseTTL)
	go func() {
		defer c.cleanupWorkers.Add(-1)
		for {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), min(channelCapacityRedisTimeout, remaining))
			_, err := client.Eval(ctx, channelWaitRemoveLua, keys, ticketID, channelWaitNotifications).Result()
			if receiptErr := client.Del(ctx, channelWaitGrantKey(owner)).Err(); err == nil {
				err = receiptErr
			}
			if !receiptOnly {
				for index, member := range members {
					if memberErr := client.ZRem(ctx, channelCapacityOwnersKey, member).Err(); err == nil {
						err = memberErr
					}
					if probeErr := channelWaitProbeScript.Run(ctx, client, []string{busyKeys[index]}, member, "release", channelWaitNotifications).Err(); err == nil {
						err = probeErr
					}
				}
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

// Called with localChannelWait.mu held, before the ordinary local admission
// counter lock. A newcomer cannot consume a slot promised to existing waiters.
func localChannelHasWaiters(channelID int) bool {
	for _, entry := range localChannelWait.entries {
		if entry.ctx.Err() == nil && slices.ContainsFunc(entry.candidates, func(candidate ChannelWaitCandidate) bool { return candidate.ChannelID == channelID }) {
			return true
		}
	}
	return false
}

// Shared queue containers retain a full liveness TTL on every touch: the
// shortest request must not expire another request's global/user/pool set.
// Individual scores and ticket hashes alone use the fixed request deadline.
var channelWaitRegisterScript = redis.NewScript(`
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local expiry=tonumber(redis.call('ZSCORE',KEYS[1],ARGV[1]) or '0')
local userExpiry=tonumber(redis.call('ZSCORE',KEYS[2],ARGV[1]) or '0')
local saved=redis.call('HMGET',KEYS[4],'sequence','deadline','queues')
local queues={}
for i=5,#KEYS do queues[#queues+1]=KEYS[i] end
local signature=table.concat(queues,'\n')
if expiry~=0 or userExpiry~=0 or saved[1] then
  local seq,deadline=tonumber(saved[1]),tonumber(saved[2])
  if expiry<=now or userExpiry~=expiry or not seq or not deadline or deadline<=now or expiry>deadline or saved[3]~=signature then return {-1,0} end
  if tonumber(ARGV[5] or '0')>0 and tonumber(ARGV[5])~=seq then return {-1,0} end
  if tonumber(ARGV[7] or '0')>0 and tonumber(ARGV[7])~=deadline then return {-1,0} end
  for i=5,#KEYS do if tonumber(redis.call('ZSCORE',KEYS[i],ARGV[1]) or '0')~=seq then return {-1,0} end end
  return {seq,deadline}
end
local deadline=tonumber(ARGV[7] or '0')
if deadline<=0 then deadline=now+tonumber(ARGV[2]) end
local ttl=math.min(deadline-now,tonumber(ARGV[6]))
if ttl<=0 then return {-1,0} end
redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now)
redis.call('ZREMRANGEBYSCORE',KEYS[2],'-inf',now)
if redis.call('ZCARD',KEYS[1])>=tonumber(ARGV[3]) or redis.call('ZCARD',KEYS[2])>=tonumber(ARGV[4]) then return {0,0} end
local seq=tonumber(ARGV[5]) or 0
local latest=tonumber(redis.call('GET',KEYS[3]) or '0')
if seq>0 then
  if seq>latest then redis.call('SET',KEYS[3],seq) end
else
  seq=redis.call('INCR',KEYS[3])
end
if seq<=0 or seq>9007199254740991 then return {-1,0} end
redis.call('PERSIST',KEYS[3])
redis.call('HSET',KEYS[4],'sequence',seq,'deadline',deadline,'queues',signature)
redis.call('PEXPIRE',KEYS[4],ttl)
redis.call('ZADD',KEYS[1],now+ttl,ARGV[1]); redis.call('ZADD',KEYS[2],now+ttl,ARGV[1])
for i=5,#KEYS do redis.call('ZADD',KEYS[i],seq,ARGV[1]); redis.call('PEXPIRE',KEYS[i],ARGV[6]) end
redis.call('PEXPIRE',KEYS[1],ARGV[6]); redis.call('PEXPIRE',KEYS[2],ARGV[6])
return {seq,deadline}
`)

// Refresh only an intact live registration. Fixed deadline and FIFO metadata
// are Redis facts; a gateway clock step cannot extend or resurrect a ticket.
const channelWaitRenewLua = `
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local expiry=tonumber(redis.call('ZSCORE',KEYS[1],ARGV[1]) or '0')
local userExpiry=tonumber(redis.call('ZSCORE',KEYS[2],ARGV[1]) or '0')
local saved=redis.call('HMGET',KEYS[3],'sequence','deadline','queues')
local seq,deadline=tonumber(saved[1]),tonumber(saved[2])
if expiry<=now or userExpiry~=expiry or not seq or seq~=tonumber(ARGV[2]) or not deadline or deadline~=tonumber(ARGV[4]) or deadline<=now or expiry>deadline then return 0 end
local queues={}
for i=5,#KEYS do
  queues[#queues+1]=KEYS[i]
  if tonumber(redis.call('ZSCORE',KEYS[i],ARGV[1]) or '0')~=seq then return 0 end
end
if saved[3]~=table.concat(queues,'\n') then return 0 end
local ttl=math.min(deadline-now,tonumber(ARGV[3]))
redis.call('ZADD',KEYS[1],now+ttl,ARGV[1]); redis.call('ZADD',KEYS[2],now+ttl,ARGV[1])
redis.call('PEXPIRE',KEYS[1],ARGV[3]); redis.call('PEXPIRE',KEYS[2],ARGV[3])
redis.call('PEXPIRE',KEYS[3],ttl)
redis.call('PERSIST',KEYS[4])
for i=5,#KEYS do redis.call('PEXPIRE',KEYS[i],ARGV[3]) end
return 1
`

// Pool migration proves both original liveness tickets and exact memberships
// atomically. Replay confirms the already-moved registration without renewal.
const channelWaitMoveLua = `
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local expiry=tonumber(redis.call('ZSCORE',KEYS[1],ARGV[1]) or '0')
local userExpiry=tonumber(redis.call('ZSCORE',KEYS[2],ARGV[1]) or '0')
local saved=redis.call('HMGET',KEYS[3],'sequence','deadline','queues')
local seq,deadline=tonumber(saved[1]),tonumber(saved[2])
if expiry<=now or userExpiry~=expiry or not seq or seq~=tonumber(ARGV[2]) or not deadline or deadline~=tonumber(ARGV[5]) or deadline<=now or expiry>deadline then return 0 end
local old=tonumber(ARGV[3])
local oldQueues,newQueues={},{}
for i=4,old+3 do oldQueues[#oldQueues+1]=KEYS[i] end
for i=old+4,#KEYS do newQueues[#newQueues+1]=KEYS[i] end
local oldSignature,newSignature=table.concat(oldQueues,'\n'),table.concat(newQueues,'\n')
if saved[3]==newSignature then
  for i=old+4,#KEYS do if tonumber(redis.call('ZSCORE',KEYS[i],ARGV[1]) or '0')~=seq then return 0 end end
  return 1
end
if saved[3]~=oldSignature then return 0 end
for i=4,old+3 do if tonumber(redis.call('ZSCORE',KEYS[i],ARGV[1]) or '0')~=seq then return 0 end end
for i=old+4,#KEYS do
  local score=redis.call('ZSCORE',KEYS[i],ARGV[1])
  if score and tonumber(score)~=seq then return 0 end
end
for i=4,old+3 do redis.call('ZREM',KEYS[i],ARGV[1]) end
for i=old+4,#KEYS do
  redis.call('ZADD',KEYS[i],seq,ARGV[1]); redis.call('PEXPIRE',KEYS[i],ARGV[4])
end
redis.call('HSET',KEYS[3],'queues',newSignature)
return 1
`

const channelWaitRemoveLua = `
for i=1,#KEYS-1 do redis.call('ZREM',KEYS[i],ARGV[1]) end
redis.call('DEL',KEYS[#KEYS])
redis.call('PUBLISH',ARGV[2],'release')
return 1
`

var channelWaitRemoveScript = redis.NewScript(channelWaitRemoveLua)

// All queued grants use the same canonical multi-resource transaction.
const channelWaitAcquireLua = channelPoolWaitAcquireLua

var channelWaitBusyScript = redis.NewScript(`
local clock = redis.call('TIME')
local now = clock[1]*1000 + math.floor(clock[2]/1000)
local attempts = math.min(6,redis.call('HINCRBY',KEYS[1],'attempts',1))
local ttl=tonumber(ARGV[3] or '30000')
local delay = math.min(ttl,math.max(tonumber(ARGV[1]), math.min(30000,1000*2^(attempts-1))+tonumber(ARGV[2])))
redis.call('HSET',KEYS[1],'until',now+delay)
redis.call('PEXPIRE',KEYS[1],ttl)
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
redis.call('PEXPIRE',KEYS[1],ARGV[2])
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
