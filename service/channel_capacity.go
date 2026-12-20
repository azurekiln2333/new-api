package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

const channelCapacityLeaseTTL = 30 * time.Second
const channelCapacityRedisTimeout = 2 * time.Second

const (
	channelCapacityAdmissionTimeoutEnv     = "CHANNEL_CAPACITY_ADMISSION_TIMEOUT_MS"
	channelCapacityAdmissionTimeoutDefault = 3000
	channelCapacityAdmissionTimeoutMin     = 250
	channelCapacityAdmissionTimeoutMax     = 10000
	channelCapacityAdmissionCleanupTimeout = 250 * time.Millisecond
	channelCapacityRenewalSafetyMargin     = time.Second
	channelCapacityRedisErrorLogInterval   = time.Minute
	channelCapacityReleaseRetryInterval    = time.Second
)

type channelCapacityPhase string

const (
	channelCapacityAdmissionPhase     channelCapacityPhase = "admission"
	channelCapacityRenewalPhase       channelCapacityPhase = "renewal"
	channelCapacityProbeRenewalPhase  channelCapacityPhase = "probe_renewal"
	channelCapacityQueueRegisterPhase channelCapacityPhase = "queue_register"
	channelCapacityQueueAcquirePhase  channelCapacityPhase = "queue_acquire"
	channelCapacityBusyReportPhase    channelCapacityPhase = "busy_report"
	channelCapacityReleasePhase       channelCapacityPhase = "release"
)

type channelCapacityRedisFailure struct {
	channelID  int
	phase      channelCapacityPhase
	errorClass string
}

var channelCapacityRedisErrorLog = struct {
	sync.Mutex
	lastByFailure map[channelCapacityRedisFailure]time.Time
}{lastByFailure: make(map[channelCapacityRedisFailure]time.Time)}

func channelCapacityEnforcementEnabled() bool {
	return os.Getenv("CHANNEL_CAPACITY_ENFORCEMENT") != "off"
}

func channelCapacityAdmissionTimeout() time.Duration {
	milliseconds := common.GetEnvOrDefault(channelCapacityAdmissionTimeoutEnv, channelCapacityAdmissionTimeoutDefault)
	milliseconds = max(channelCapacityAdmissionTimeoutMin, min(channelCapacityAdmissionTimeoutMax, milliseconds))
	return time.Duration(milliseconds) * time.Millisecond
}

func channelCapacityRedisErrorClass(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if err.Error() == "redis: connection pool timeout" {
		return "pool_timeout"
	}
	var networkError net.Error
	if errors.As(err, &networkError) {
		if networkError.Timeout() {
			return "timeout"
		}
		return "network"
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, redis.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "network"
	}
	var redisError redis.Error
	if errors.As(err, &redisError) {
		return "redis_server"
	}
	return "redis_command"
}

// Keep only the server request correlation, never a Gin context, credentials,
// request payload, caller deadline or cancellation, for asynchronous diagnostics.
func channelCapacityDiagnosticContext(ctx context.Context) context.Context {
	background := context.Background()
	if ctx == nil {
		return background
	}
	requestID, _ := ctx.Value(common.RequestIdKey).(string)
	if requestID == "" || len(requestID) > 128 {
		return background
	}
	for _, char := range requestID {
		if char != '-' && char != '_' && (char < '0' || char > '9') &&
			(char < 'A' || char > 'Z') && (char < 'a' || char > 'z') {
			return background
		}
	}
	return context.WithValue(background, common.RequestIdKey, requestID)
}

// phase and errorClass are fixed internal categories, never Redis error text.
// Different failure phases remain distinguishable without an unbounded map or
// per-request log flood. Suppression affects diagnostics only, not admission.
func logChannelCapacityRedisError(ctx context.Context, channelID int, phase channelCapacityPhase, errorClass string) {
	if errorClass == "canceled" || (ctx != nil && ctx.Err() != nil) {
		return
	}
	now := time.Now()
	failure := channelCapacityRedisFailure{channelID: channelID, phase: phase, errorClass: errorClass}
	channelCapacityRedisErrorLog.Lock()
	last := channelCapacityRedisErrorLog.lastByFailure[failure]
	if now.Sub(last) < channelCapacityRedisErrorLogInterval {
		channelCapacityRedisErrorLog.Unlock()
		return
	}
	for key, loggedAt := range channelCapacityRedisErrorLog.lastByFailure {
		if now.Sub(loggedAt) >= channelCapacityRedisErrorLogInterval {
			delete(channelCapacityRedisErrorLog.lastByFailure, key)
		}
	}
	if len(channelCapacityRedisErrorLog.lastByFailure) >= 4096 {
		channelCapacityRedisErrorLog.Unlock()
		return
	}
	channelCapacityRedisErrorLog.lastByFailure[failure] = now
	channelCapacityRedisErrorLog.Unlock()
	logger.LogWarn(channelCapacityDiagnosticContext(ctx), common.LogText("channel capacity Redis coordination failed: channel_id=%d phase=%s error_class=%s node=%q", channelID, phase, errorClass, common.NodeName))
}

func channelCapacityRenewalTimeout(deadline time.Time, timeout time.Duration) time.Duration {
	remaining := time.Until(deadline)
	if remaining <= channelCapacityRenewalSafetyMargin {
		return 0
	}
	return min(timeout, remaining-channelCapacityRenewalSafetyMargin)
}

// Unlimited counting is telemetry only; it must not add the full coordinator
// timeout to a request that would otherwise leave immediately.
const channelCapacityTelemetryTimeout = 500 * time.Millisecond

// A degraded owner's marker outlives several retries so a single failed retry
// does not make an incomplete cluster sample look complete.
const channelCapacityTelemetryRetry = 2 * time.Second

// The marker must outlive more than one retry interval, otherwise a reader
// landing between a marker's expiry and the next publish would see a complete
// sample while a live owner is still missing from the count.
const channelCapacityMarkerTTL = 3 * channelCapacityTelemetryRetry

// Publishing a marker after a failed registration needs its own short context:
// the registration context is usually already expired at that point. Admission
// latency stays bounded because the two attempts run sequentially with these
// fixed timeouts.
const channelCapacityMarkerTimeout = channelCapacityTelemetryTimeout / 2

func channelCapacityKey(channelID int) string {
	return fmt.Sprintf("new-api:channel-capacity:%d", channelID)
}

// The suffix attributes a live owner to a stable Key entry without changing
// the capacity set's cardinality, renewal, expiry or owner-specific release.
func channelCapacityOwner(entryID int64) string {
	owner := fmt.Sprintf("c1:%s:%s:%s", channelCapacityNodeHex(), channelPoolPolicies.bootID, uuid.NewString())
	if entryID > 0 {
		owner = fmt.Sprintf("%s|%d", owner, entryID)
	}
	return owner
}

// The marker key is shared: any gateway that lost a live owner's counter entry
// publishes a marker there, so every instance reports an incomplete sample
// instead of a silently low cluster count.
func channelCapacityMarkerKey(channelID int) string {
	return fmt.Sprintf("new-api:channel-capacity-incomplete:%d", channelID)
}

// Server time and owner tokens prevent a delayed gateway from renewing an
// expired lease or releasing the slot of a later owner. Expired owners are
// removed atomically before checking capacity; the key expires when idle.
var channelCapacityAcquireScript = redis.NewScript(channelCapacityOwnerLua + `
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
if not capacityAllowed(ARGV[2]) then return -1 end
capacityReap(KEYS[1], now)
-- A lost reply can replay this same admission after another request queued.
-- Confirm only an existing live owner, without renewing its score or key TTL.
local expiry = redis.call('ZSCORE', KEYS[1], ARGV[2])
if expiry and tonumber(expiry)>now then return 1 end
if #KEYS >= 3 then
  local head = redis.call('ZRANGE',KEYS[2],0,0)[1]
  while head do
    local deadline = redis.call('ZSCORE',KEYS[3],head)
    if deadline and tonumber(deadline)>now then return 0 end
    redis.call('ZREM',KEYS[2],head)
    head = redis.call('ZRANGE',KEYS[2],0,0)[1]
  end
end
if redis.call('ZCOUNT',KEYS[1],'('..now,'+inf') >= tonumber(ARGV[1]) then return 0 end
capacityAdd(KEYS[1], ARGV[2], now + tonumber(ARGV[3]), ARGV[3])
return 1
`)

// Unlimited channels are counted without a cap: the same lease lifecycle owns
// the owner token, while zero/unset still means "never reject".
var channelCapacityCountAdmitScript = redis.NewScript(channelCapacityOwnerLua + `
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
if not capacityAllowed(ARGV[1]) then return -1 end
capacityReap(KEYS[1], now)
capacityAdd(KEYS[1], ARGV[1], now + tonumber(ARGV[2]), ARGV[2])
return 1
`)

// Owner markers expire on their own; the write-time reap only bounds the set
// and never touches the capacity key.
var channelCapacityMarkerScript = channelCapacityCountAdmitScript

// Non-mutating read. Every invocation reads its own Redis server TIME, so the
// returned time belongs to that channel's count; a pipelined batch is not one
// atomic instant. Expired owners and markers are excluded, never reaped here.
var channelCapacityCountScript = redis.NewScript(`
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
local current = redis.call('ZCOUNT', KEYS[1], '(' .. now, '+inf')
local incomplete = redis.call('ZCOUNT', KEYS[2], '(' .. now, '+inf')
return {now, current, incomplete}
`)

// Late Key attribution changes only the member name, never its score or key
// TTL. Add before removing so a sole owner's key cannot disappear and lose its
// expiry. A same-alias replay confirms ownership without renewing it.
var channelCapacityAttributeKeyScript = redis.NewScript(channelCapacityOwnerLua + `
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
if not capacityAllowed(ARGV[1]) or not capacityAllowed(ARGV[2]) then return 0 end
local expiry = redis.call('ZSCORE', KEYS[1], ARGV[1])
if not expiry then
  local attributed = redis.call('ZSCORE', KEYS[1], ARGV[2])
  if attributed and tonumber(attributed) > now then return 1 end
  return 0
end
if tonumber(expiry) <= now then return 0 end
redis.call('ZADD', KEYS[1], expiry, ARGV[2])
capacityIndex(KEYS[1], ARGV[2], expiry, math.max(1, expiry-now))
capacityRemove(KEYS[1], ARGV[1])
return 1
`)

var channelCapacityRenewScript = redis.NewScript(channelCapacityOwnerLua + `
local clock = redis.call('TIME')
local now = clock[1] * 1000 + math.floor(clock[2] / 1000)
if not capacityAllowed(ARGV[1]) then return 0 end
capacityReap(KEYS[1], now)
local owner = ARGV[1]
local expiry = redis.call('ZSCORE', KEYS[1], owner)
-- Attribution can have committed even when its reply was lost. Both names
-- belong to this same lease; neither lookup can recreate an expired owner.
if not expiry and ARGV[3] and ARGV[3] ~= '' then
  owner = ARGV[3]
  expiry = redis.call('ZSCORE', KEYS[1], owner)
end
if not expiry or tonumber(expiry) <= now then return 0 end
capacityAdd(KEYS[1], owner, now + tonumber(ARGV[2]), ARGV[2])
return 1
`)

// channelCapacityReleaseLua removes every listed owner member from every
// listed key through the shared index-aware remove, so the node owner index
// never keeps a pointer to a member the ZSET no longer holds.
const channelCapacityReleaseLua = channelCapacityOwnerLua + `
for _,key in ipairs(KEYS) do
  for _,owner in ipairs(ARGV) do capacityRemove(key,owner) end
end
return 1
`

var channelCapacityReleaseScript = redis.NewScript(channelCapacityReleaseLua)

// Local accounting is published under two process locks: localChannelCapacity
// is always taken first, then localChannelPools. localChannelIdle serializes
// admission and queue registration/dispatch (localChannelIdle ->
// localChannelCapacity -> localChannelPools); a waiter probe and a local
// admission hold it, so no path takes localChannelIdle while holding a capacity
// lock or localChannelWait.mu. Writers that publish a total, a pool count and a
// Key attribution hold both capacity locks, so a local reader takes the same
// two locks in the same order and observes every value of one instant.
var localChannelCapacity = struct {
	sync.Mutex
	active        map[int]int
	activeEntries map[int]map[int64]int
}{active: make(map[int]int), activeEntries: make(map[int]map[int64]int)}

// channelCapacityLostOwners counts live unlimited attempts on this gateway that
// are outside the shared count. It makes the local sampler report unavailable
// even when the shared marker could not be published, which is the case during
// a coordinator outage or a one-sided partition. It cannot discover another
// gateway's partition; the cluster sample is therefore best effort and may
// briefly undercount, never a claimed exact value.
var channelCapacityLostOwners = struct {
	sync.Mutex
	counts map[int]int
}{counts: make(map[int]int)}

func addLostChannelCapacityOwner(channelID int) {
	channelCapacityLostOwners.Lock()
	channelCapacityLostOwners.counts[channelID]++
	channelCapacityLostOwners.Unlock()
}

func removeLostChannelCapacityOwner(channelID int) {
	channelCapacityLostOwners.Lock()
	if remaining := channelCapacityLostOwners.counts[channelID] - 1; remaining > 0 {
		channelCapacityLostOwners.counts[channelID] = remaining
	} else {
		delete(channelCapacityLostOwners.counts, channelID)
	}
	channelCapacityLostOwners.Unlock()
}

func hasLostChannelCapacityOwner(channelID int) bool {
	channelCapacityLostOwners.Lock()
	defer channelCapacityLostOwners.Unlock()
	return channelCapacityLostOwners.counts[channelID] > 0
}

// ChannelCapacityLease owns one admitted upstream attempt. The caller must
// release it after the handler/connection has closed, even on panic. Renewal
// continues until cleanup: native submission streams deliberately outlive the
// client. Unlimited channels are counted without a cap: they own a local count
// plus a best-effort shared owner entry, and their telemetry loss is recorded
// instead of canceling the traffic.
type ChannelCapacityLease struct {
	ctx       context.Context
	control   context.Context
	cancel    context.CancelCauseFunc
	once      sync.Once
	channelID int
	entryID   int64
	pool      *channelCapacityPool
	poolKey   string
	// memoryAdmitted marks an attempt published in the local maps: its channel
	// total, its pool counts and its Key attribution, dropped together by the
	// final local cleanup.
	memoryAdmitted bool
	// localTotal, localDirect, localPool and localKey record exactly which
	// local slots this lease published, so release returns only what it took:
	// one channel total, one channel-path slot (directActive), its named pool
	// slot (pool 0 for an inherited Key, the numbered pool for a positive
	// Key) and one Key attribution.
	localTotal  bool
	localDirect bool
	localPool   *channelCapacityPool
	localKey    bool
	// inheritedUnlimited marks an inherited Key admitted without a limit:
	// it still spends the channel's shared pool (pool 0) like an inherited Key
	// on a limited channel. An explicit-zero Key never sets it.
	inheritedUnlimited        bool
	poolGeneration            int64
	policyRelease             func()
	poolPolicy                *channelPoolPolicy
	initializePoolCoordinator bool
	client                    *redis.Client
	key                       string
	owner                     string
	done                      chan struct{}
	leaseExpiry               atomic.Int64
	probeExpiry               atomic.Int64
	renewalRetry              atomic.Bool
	// unlimited leases count without rejecting. A telemetry failure may never
	// cancel their traffic, so their context carries a typed-nil lease and a
	// separate retention handle.
	unlimited bool
	// handleMu guards the retention handle count. The owning attempt holds one;
	// each detached continuation that asks for cancellation support holds one
	// more, so draining the attempt cannot drop work that is still running.
	// handleMu also fences queued Key attribution against final release.
	handleMu                sync.Mutex
	handles                 int
	drained                 bool
	keyAttributionAttempted bool
	// telemetryMu guards the owner-entry state shared by maintenance and
	// release, and serializes queued attribution with renewal. owner and
	// waitProbeOwner remain immutable; attributedOwner is a same-lease alias.
	// Release stops maintenance before reading the stabilized telemetry state.
	telemetryMu         sync.Mutex
	attributedOwner     string
	telemetryRegistered bool
	telemetryMarker     bool
	telemetryLost       bool
	markerKey           string
	waitCoordinator     *channelWaitCoordinator
	waitProbeOwner      string
	waitBusyKey         string
	waitProbeAvailable  atomic.Bool
	releaseRetryStarted atomic.Bool
	// Release publishes this handle before returning when cleanup is scheduled.
	// It closes after notification and lost-owner bookkeeping have finished.
	releaseCleanupDone chan struct{}
}

type channelCapacityContextKey struct{}

// channelCapacityUnlimitedKey carries the unlimited retention handle across a
// deliberate context.WithoutCancel. It deliberately does not carry a
// cancellable lease: unlimited admission has no coordination loss to propagate,
// and a stale detached context must never rebind a new attempt's lease.
type channelCapacityUnlimitedKey struct{}

func newChannelCapacityLease(parent context.Context, channelID int) *ChannelCapacityLease {
	control, cancelControl := context.WithCancelCause(channelCapacityDiagnosticContext(parent))
	ctx, cancelRequest := context.WithCancelCause(parent)
	lease := &ChannelCapacityLease{control: control, channelID: channelID, cancel: func(cause error) {
		cancelControl(cause)
		cancelRequest(cause)
	}}
	// Mask an inherited unlimited counting handle: a detached previous attempt's
	// context must not make this limited attempt retain that old owner.
	ctx = context.WithValue(ctx, channelCapacityUnlimitedKey{}, (*ChannelCapacityLease)(nil))
	lease.ctx = context.WithValue(ctx, channelCapacityContextKey{}, lease)
	return lease
}

// WithChannelCapacityCancellation restores lease-loss cancellation after a
// deliberate context.WithoutCancel. Client cancellation remains detached; the
// admitted provider work must still stop if its distributed slot is lost.
// An unlimited attempt has no slot to lose, but its detached continuation keeps
// the attempt's counting handle until both the attempt and that continuation
// finish, so a long detached stream is not reported as gone.
func WithChannelCapacityCancellation(ctx context.Context) (context.Context, context.CancelFunc) {
	lease, _ := ctx.Value(channelCapacityContextKey{}).(*ChannelCapacityLease)
	if lease == nil {
		if unlimited, _ := ctx.Value(channelCapacityUnlimitedKey{}).(*ChannelCapacityLease); unlimited != nil {
			if unlimited.poolPolicy != nil {
				retained := unlimited.retainCountingHandle()
				bound, cancel := context.WithCancelCause(ctx)
				stop := context.AfterFunc(unlimited.control, func() { cancel(context.Cause(unlimited.control)) })
				if cause := context.Cause(unlimited.control); cause != nil {
					cancel(cause)
				}
				return bound, func() { stop(); cancel(context.Canceled); retained() }
			}
			return ctx, unlimited.retainCountingHandle()
		}
		return ctx, func() {}
	}
	bound, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(lease.control, func() { cancel(context.Cause(lease.control)) })
	if cause := context.Cause(lease.control); cause != nil {
		cancel(cause)
	}
	return bound, func() { stop(); cancel(context.Canceled) }
}

func (l *ChannelCapacityLease) Context() context.Context {
	if l == nil {
		return context.Background()
	}
	return l.ctx
}

// trackKey keeps only the stable allocation identity, never the credential or
// Gin context. Redis leases also retain a local identity so a failed shared
// read can report known live entries as unavailable instead of false zeros.
// Callers that also publish a channel total, a pool count or the lease's
// admitted state for local readers hold localChannelCapacity, then
// localChannelPools, and call the Locked helpers on values no reader can
// observe yet. No caller invokes this method while holding either lock.
func (l *ChannelCapacityLease) trackKey(entryID int64) {
	if entryID <= 0 || l.entryID > 0 {
		return
	}
	l.entryID = entryID
	localChannelCapacity.Lock()
	trackKeyLocked(l.channelID, entryID)
	l.localKey = l.memoryAdmitted
	localChannelCapacity.Unlock()
}

// trackKeyLocked adds one Key attribution. The caller holds
// localChannelCapacity.
func trackKeyLocked(channelID int, entryID int64) {
	if entryID <= 0 {
		return
	}
	entries := localChannelCapacity.activeEntries[channelID]
	if entries == nil {
		entries = make(map[int64]int)
		localChannelCapacity.activeEntries[channelID] = entries
	}
	entries[entryID]++
}

// dropLocalTotalLocked removes one channel-total holder. The caller holds
// localChannelCapacity.
func dropLocalTotalLocked(channelID int) {
	if localChannelCapacity.active[channelID]--; localChannelCapacity.active[channelID] == 0 {
		delete(localChannelCapacity.active, channelID)
	}
}

// AttributeSelectedKey binds a queued grant after successful channel setup.
// Attribution is telemetry only: a failed or ambiguous Redis write keeps the
// admitted lease usable, with both possible member names owned by its cleanup.
func (l *ChannelCapacityLease) AttributeSelectedKey(c *gin.Context) {
	if l == nil || l.waitCoordinator == nil {
		return
	}
	entryID := selectedChannelCapacityEntryID(c, l.channelID)
	if entryID <= 0 {
		return
	}
	l.handleMu.Lock()
	defer l.handleMu.Unlock()
	if l.drained || l.entryID > 0 || l.keyAttributionAttempted {
		return
	}
	l.keyAttributionAttempted = true
	if l.client != nil {
		l.telemetryMu.Lock()
		defer l.telemetryMu.Unlock()
		if l.control.Err() != nil {
			return
		}
		timeout := channelCapacityRenewalTimeout(l.renewalDeadline(), channelCapacityTelemetryTimeout)
		if timeout <= 0 {
			return
		}
		// Retain the alias even on a lost reply: renewal and release must cover
		// the name Redis actually holds without changing queue probe identity.
		l.attributedOwner = fmt.Sprintf("%s|%d", l.owner, entryID)
		ctx, cancel := context.WithTimeout(l.control, timeout)
		attributed, err := channelCapacityAttributeKeyScript.Run(ctx, l.client, []string{l.key}, l.owner, l.attributedOwner).Int()
		cancel()
		if err != nil || attributed != 1 {
			return
		}
	}
	l.trackKey(entryID)
}

// redisOwnerMembers includes an alias whose attribution reply was lost. Both
// members identify this lease alone; release never removes a successor owner.
func (l *ChannelCapacityLease) redisOwnerMembers() []any {
	l.telemetryMu.Lock()
	defer l.telemetryMu.Unlock()
	return l.redisOwnerMembersLocked()
}

func (l *ChannelCapacityLease) redisOwnerMembersLocked() []any {
	owners := []any{l.owner}
	if l.attributedOwner != "" && l.attributedOwner != l.owner {
		owners = append(owners, l.attributedOwner)
	}
	return owners
}

// releaseKey follows the lease's single final cleanup, including an unlimited
// attempt retained by detached work. Renewal never increments the count.
func (l *ChannelCapacityLease) releaseKey() {
	localChannelCapacity.Lock()
	l.releaseLocalKeyLocked()
	localChannelCapacity.Unlock()
}

// releaseLocalKeyLocked drops this lease's stable Key attribution. The caller
// holds localChannelCapacity.
func (l *ChannelCapacityLease) releaseLocalKeyLocked() {
	if l.entryID <= 0 {
		return
	}
	entries := localChannelCapacity.activeEntries[l.channelID]
	if remaining := entries[l.entryID] - 1; remaining > 0 {
		entries[l.entryID] = remaining
	} else {
		delete(entries, l.entryID)
	}
	if len(entries) == 0 {
		delete(localChannelCapacity.activeEntries, l.channelID)
	}
}

// Err reports coordination loss separately from client cancellation and from
// the transport error resulting from canceling an admitted attempt.
func (l *ChannelCapacityLease) Err() *types.NewAPIError {
	if l == nil {
		return nil
	}
	var apiErr *types.NewAPIError
	if l.control != nil && errors.As(context.Cause(l.control), &apiErr) && IsChannelCapacityError(apiErr) {
		return apiErr
	}
	return nil
}

// retainCountingHandle holds the unlimited attempt's counting owner across a
// detached continuation. A drained or released owner is never revived, so a
// stale detached context from a previous attempt cannot resurrect it.
func (l *ChannelCapacityLease) retainCountingHandle() context.CancelFunc {
	l.handleMu.Lock()
	if l.drained || !l.unlimited {
		l.handleMu.Unlock()
		return func() {}
	}
	l.handles++
	l.handleMu.Unlock()
	var once sync.Once
	return func() { once.Do(l.releaseCountingHandle) }
}

// releaseCountingHandle drops one holder. The last holder performs cleanup, so
// the attempt's own Release after a detached continuation still counts it once.
func (l *ChannelCapacityLease) releaseCountingHandle() {
	l.handleMu.Lock()
	if l.drained {
		l.handleMu.Unlock()
		return
	}
	l.handles--
	last := l.handles <= 0
	if last {
		l.drained = true
	}
	l.handleMu.Unlock()
	if last {
		l.releaseUnlimited()
	}
}

func (l *ChannelCapacityLease) Release() {
	if l == nil || l.cancel == nil {
		return
	}
	if l.unlimited {
		// The owning attempt contributes exactly one holder, so repeated Release
		// calls cannot drain a count a detached continuation still holds.
		l.once.Do(l.releaseCountingHandle)
		return
	}
	l.once.Do(func() {
		// Cancel before waiting for attribution's lifecycle fence, so telemetry
		// cannot delay the existing upstream cancellation/maintenance stop.
		l.cancel(context.Canceled)
		l.handleMu.Lock()
		l.drained = true
		l.handleMu.Unlock()
		defer l.releaseWaitProbe()
		if l.policyRelease != nil {
			defer l.policyRelease()
		}
		if l.client != nil {
			<-l.done
			if l.pool != nil {
				l.releasePool()
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
			defer cancel()
			_, err := channelCapacityReleaseScript.Run(ctx, l.client, []string{l.key}, l.redisOwnerMembers()...).Result()
			if err != nil {
				l.scheduleReleaseCleanup(false, false, channelCapacityRedisErrorClass(err))
			}
			_ = l.client.Publish(ctx, channelWaitNotifications, "release").Err()
			l.releaseLocalMemory()
			return
		}
		// One critical section under the outer capacity lock returns exactly
		// the local slots this lease published (numbered pool, unpooled
		// channel-path slot, Key attribution and channel total).
		l.releaseLocalMemory()
		localChannelWait.notify()
	})
}

func channelCapacityError(code types.ErrorCode) *types.NewAPIError {
	status, message := http.StatusTooManyRequests, i18n.MsgChannelCapacitySaturated
	if code == types.ErrorCodeChannelCapacityUnavailable {
		status, message = http.StatusServiceUnavailable, i18n.MsgChannelCapacityUnavailable
	} else if code == types.ErrorCodeChannelCapacityQueueFull {
		message = i18n.MsgChannelCapacityQueueFull
	} else if code == types.ErrorCodeChannelCapacityWaitTimeout {
		message = i18n.MsgChannelCapacityWaitTimeout
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.Translate("", message)), code, status, types.ErrOptionWithSkipRetry())
}

func IsChannelCapacityError(err *types.NewAPIError) bool {
	return err != nil && (err.GetErrorCode() == types.ErrorCodeChannelCapacitySaturated || err.GetErrorCode() == types.ErrorCodeChannelCapacityUnavailable || err.GetErrorCode() == types.ErrorCodeChannelCapacityQueueFull || err.GetErrorCode() == types.ErrorCodeChannelCapacityWaitTimeout)
}

func AcquireChannelCapacity(ctx context.Context, channelID int, settings dto.ChannelSettings) (*ChannelCapacityLease, *types.NewAPIError) {
	return acquireChannelCapacity(ctx, channelID, settings, 0)
}

func selectedChannelCapacityEntryID(c *gin.Context, channelID int) int64 {
	allocation, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if allocation.ChannelID == channelID && allocation.EntryID > 0 {
		return allocation.EntryID
	}
	return 0
}

// AcquireSelectedChannelCapacity attributes the selected Key while keeping ctx
// as the lease's parent, so a WebSocket session can outlive a message context.
// Like AcquireChannelCapacity, it leaves capacity error translation unchanged.
func AcquireSelectedChannelCapacity(ctx context.Context, c *gin.Context, channelID int, settings dto.ChannelSettings) (*ChannelCapacityLease, *types.NewAPIError) {
	allocation, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if allocation.ChannelID == channelID && allocation.EntryID > 0 && allocation.Revision > 0 {
		return AcquireAllocationChannelCapacity(ctx, allocation)
	}
	return acquireChannelCapacity(ctx, channelID, settings, selectedChannelCapacityEntryID(c, channelID))
}

func acquireChannelCapacity(ctx context.Context, channelID int, settings dto.ChannelSettings, entryID int64) (*ChannelCapacityLease, *types.NewAPIError) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeDoRequestFailed, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
	}
	limit := 0
	if settings.MaxConcurrentRequests != nil && *settings.MaxConcurrentRequests > 0 {
		limit = *settings.MaxConcurrentRequests
	}
	if limit == 0 || !channelCapacityEnforcementEnabled() {
		return acquireUnlimitedChannelCapacity(ctx, channelID, entryID), nil
	}
	if !common.RedisEnabled {
		localChannelIdle.Lock()
		defer localChannelIdle.Unlock()
		if localChannelHasWaiters(channelID) {
			return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
		}
		// One critical section under the outer capacity lock publishes exactly the
		// slots this attempt takes: a pooled Key attempt takes its numbered pool
		// and one channel total; a channel-path attempt takes one unpooled
		// directActive slot (the channel shared pool) and one channel total, plus
		// the Key attribution when it carries one.
		localChannelCapacity.Lock()
		localChannelPools.Lock()
		if localChannelPools.poolLimitReachedLocked(channelID, nil, limit) {
			localChannelPools.Unlock()
			localChannelCapacity.Unlock()
			return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
		}
		try := newChannelCapacityLease(ctx, channelID)
		try.entryID, try.memoryAdmitted = entryID, true
		localChannelPools.admitLocked(channelID, nil, nil)
		try.localDirect = true
		localChannelCapacity.active[channelID]++
		try.localTotal = true
		if entryID > 0 {
			trackKeyLocked(channelID, entryID)
			try.localKey = true
		}
		localChannelPools.Unlock()
		localChannelCapacity.Unlock()
		return try, nil
	}
	// A configured shared coordinator must never degrade into independent
	// per-process admission, including during startup/reconnection failures.
	if common.RDB == nil {
		logChannelCapacityRedisError(ctx, channelID, channelCapacityAdmissionPhase, "coordinator_missing")
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	return acquireRedisChannelCapacityForEntry(ctx, common.RDB, channelID, limit, entryID)
}

// acquireUnlimitedChannelCapacity counts an attempt without ever rejecting it.
// Native submission retries can carry a detached previous attempt's context
// values, so the lease context keeps a typed-nil lease and cannot rebind that
// old attempt; counting never becomes an admission or cancellation signal.
func acquireUnlimitedChannelCapacity(ctx context.Context, channelID int, entryID int64, prepared ...func(*ChannelCapacityLease)) *ChannelCapacityLease {
	control, cancelControl := context.WithCancelCause(context.Background())
	lease := &ChannelCapacityLease{
		ctx:       context.WithValue(ctx, channelCapacityContextKey{}, (*ChannelCapacityLease)(nil)),
		control:   control,
		cancel:    cancelControl,
		channelID: channelID,
		unlimited: true,
		handles:   1,
		markerKey: channelCapacityMarkerKey(channelID),
	}
	lease.leaseExpiry.Store(time.Now().Add(channelCapacityLeaseTTL).UnixNano())
	lease.ctx = context.WithValue(lease.ctx, channelCapacityUnlimitedKey{}, lease)
	if len(prepared) > 0 {
		prepared[0](lease)
	}
	// The local owner lifecycle exists in both modes: it is the instance's
	// sample in memory mode and the last-resort signal when the shared count is
	// known to be missing this live attempt. The channel total, the pool slot
	// and the Key attribution are published in one critical section.
	lease.entryID, lease.memoryAdmitted = entryID, true
	localChannelCapacity.Lock()
	localChannelPools.Lock()
	switch {
	case lease.pool != nil && lease.pool.entryID > 0:
		// A positive Key owns its numbered pool.
		localChannelPools.admitLocked(channelID, lease.pool, &lease.poolKey)
		lease.localPool = lease.pool
	case lease.pool == nil:
		// A channel-path attempt holds one channel-path slot (the shared pool).
		localChannelPools.admitLocked(channelID, nil, nil)
		lease.localDirect = true
	case lease.inheritedUnlimited:
		// An inherited Key on an unlimited channel still spends the shared
		// channel pool (pool 0).
		pool0 := sharedPool(channelID)
		localChannelPools.admitLocked(channelID, &pool0, &lease.poolKey)
		lease.localPool = &pool0
	}
	wakeWaiters := localChannelCapacity.active[channelID] == 0
	localChannelCapacity.active[channelID]++
	lease.localTotal = true
	if entryID > 0 {
		trackKeyLocked(channelID, entryID)
		lease.localKey = true
	}
	localChannelPools.Unlock()
	localChannelCapacity.Unlock()
	if wakeWaiters && !common.RedisEnabled {
		localChannelWait.notify()
	}
	if !common.RedisEnabled {
		return lease
	}
	key := channelCapacityKey(channelID)
	owner := channelCapacityOwner(entryID)
	if common.RDB == nil {
		// A coordinator may appear while this attempt is still running. Until it
		// does, this live attempt is outside the shared count, so keep the local
		// lost-owner record until release: a later sample must report unavailable
		// rather than a false zero. The traffic itself is never rejected.
		lease.telemetryMu.Lock()
		lease.telemetryLost = true
		lease.telemetryMu.Unlock()
		addLostChannelCapacityOwner(channelID)
		return lease
	}
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityTelemetryTimeout)
	var counted int
	var err error
	if claimErr := ensureChannelCapacityNodeClaimed(commandCtx, common.RDB); claimErr != nil {
		// The attempt itself is never rejected; it stays outside the shared
		// count with a local lost-owner signal until release.
		err = claimErr
	} else if lease.poolPolicy != nil {
		counted, err = channelPoolTelemetryScript.Run(commandCtx, common.RDB, []string{key, channelCapacityControlKey(channelID)}, owner, channelCapacityLeaseTTL.Milliseconds(), channelPoolPolicies.bootID).Int()
	} else {
		counted, err = channelCapacityCountAdmitScript.Run(commandCtx, common.RDB, []string{key}, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
	}
	cancel()
	if lease.poolPolicy != nil && err == nil && counted == -1 {
		lease.client, lease.key, lease.owner = common.RDB, key, owner
		lease.cancel(channelCapacityError(types.ErrorCodeChannelCapacityUnavailable))
		return lease
	}
	if err == nil && counted == 1 {
		lease.client, lease.key, lease.owner = common.RDB, key, owner
		lease.done = make(chan struct{})
		lease.leaseExpiry.Store(time.Now().Add(channelCapacityLeaseTTL).UnixNano())
		lease.telemetryRegistered = true
		go lease.maintainUnlimited()
		return lease
	}
	if err == nil {
		// The write outcome is ambiguous; expiration bounds this token.
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), channelCapacityTelemetryTimeout)
		_ = channelCapacityReleaseScript.Run(cleanupCtx, common.RDB, []string{key}, owner).Err()
		cleanupCancel()
	}
	// A failed registration leaves a live owner outside the shared count. Publish
	// the shared marker with its own bounded context (the registration context
	// has usually expired by now) and record the owner locally as a last-resort
	// signal. The maintenance loop then retries registration immediately.
	lease.client, lease.key, lease.owner = common.RDB, key, owner
	lease.done = make(chan struct{})
	lease.telemetryLost = true
	addLostChannelCapacityOwner(channelID)
	if lease.publishTelemetryMarker() == nil {
		lease.telemetryMarker = true
	}
	go lease.maintainUnlimited()
	return lease
}

// publishTelemetryMarker records this owner in the shared incomplete set with
// an independent short context, so a registration timeout cannot also doom the
// marker write.
func (l *ChannelCapacityLease) publishTelemetryMarker() error {
	markerCtx, markerCancel := context.WithTimeout(context.Background(), channelCapacityMarkerTimeout)
	defer markerCancel()
	marked, err := channelCapacityMarkerScript.Run(markerCtx, l.client, []string{l.markerKey}, l.owner, channelCapacityMarkerTTL.Milliseconds()).Int()
	if err == nil && marked != 1 {
		return errors.New("channel capacity marker boot was superseded")
	}
	return err
}

// releaseUnlimited stops the maintenance loop first, then reads the owner state
// it stabilized, then drains the local lifecycle and this owner's exact
// coordinator entries. The owner entry is removed unconditionally: an ambiguous
// write may have registered it even though this gateway never saw a success.
// Losing telemetry never resurrects a drained owner.
func (l *ChannelCapacityLease) releaseUnlimited() {
	defer l.releaseWaitProbe()
	if l.policyRelease != nil {
		defer l.policyRelease()
	}
	l.cancel(context.Canceled)
	if l.done != nil {
		<-l.done
	}
	l.telemetryMu.Lock()
	lost := l.telemetryLost
	owners := l.redisOwnerMembersLocked()
	l.telemetryRegistered, l.telemetryMarker, l.telemetryLost = false, false, false
	l.telemetryMu.Unlock()
	releaseCtx, releaseCancel := context.WithTimeout(context.Background(), channelCapacityTelemetryTimeout)
	var releaseErr error
	if l.client != nil {
		keys := []string{l.key, l.markerKey}
		if l.poolKey != "" {
			keys = append(keys, l.poolKey)
		}
		_, releaseErr = channelCapacityReleaseScript.Run(releaseCtx, l.client, keys, owners...).Result()
	}
	releaseCancel()
	if releaseErr != nil {
		if !l.scheduleReleaseCleanup(true, lost, channelCapacityRedisErrorClass(releaseErr)) && lost {
			removeLostChannelCapacityOwner(l.channelID)
		}
	} else if lost {
		removeLostChannelCapacityOwner(l.channelID)
	}
	// Every slot this lease took is returned by releaseLocalMemory: its
	// numbered pool slot, its unpooled channel-path slot, its Key attribution
	// and its channel total. In memory mode the caller is released and the
	// queue woken; in Redis mode the shared owner entry is gone first and the
	// local shadow slots follow.
	l.releaseLocalMemory()
	if !common.RedisEnabled {
		localChannelWait.notify()
	}
}

// releaseLocalMemory returns the local slots this lease published, in one
// critical section under the outer capacity lock: its named pool slot, its
// channel-path slot, its Key attribution and its channel total. Slots it
// never took are not touched, so one holder's release never disturbs another
// holder of the same Key or the channel.
func (l *ChannelCapacityLease) releaseLocalMemory() {
	localChannelCapacity.Lock()
	localChannelPools.Lock()
	if l.localPool != nil {
		localChannelPools.releaseLocked(l.localPool, l.channelID)
	}
	if l.localDirect {
		localChannelPools.releaseLocked(nil, l.channelID)
	}
	if l.localKey {
		l.releaseLocalKeyLocked()
	}
	if l.localTotal {
		dropLocalTotalLocked(l.channelID)
	}
	localChannelPools.Unlock()
	localChannelCapacity.Unlock()
}

// scheduleReleaseCleanup retries removal of this lease's own Redis members
// after the request-path release attempt has returned. Each failed lease owns
// at most one worker. Maintenance has already joined, so one TTL from scheduling
// also covers a renewal that Redis applied without a confirmed reply. A later
// confirmed expiry can extend cleanup, never admitted ownership. It never resets
// a key, removes another owner, or changes admission state.
func (l *ChannelCapacityLease) scheduleReleaseCleanup(includeMarker, clearLostOwner bool, errorClass string) bool {
	if l.client == nil || !l.releaseRetryStarted.CompareAndSwap(false, true) {
		return false
	}
	client, key, poolKey, markerKey, channelID := l.client, l.key, l.poolKey, l.markerKey, l.channelID
	includePool := poolKey != "" && !l.unlimited
	owners := l.redisOwnerMembers()
	diagnosticCtx := channelCapacityDiagnosticContext(l.control)
	deadline := time.Now().Add(channelCapacityLeaseTTL)
	if expiry := l.leaseExpiry.Load(); expiry > 0 {
		confirmedExpiry := time.Unix(0, expiry)
		if confirmedExpiry.After(deadline) {
			deadline = confirmedExpiry
		}
	}
	if !deadline.After(time.Now()) {
		return false
	}
	cleanupDone := make(chan struct{})
	l.releaseCleanupDone = cleanupDone
	go func() {
		defer close(cleanupDone)
		if clearLostOwner {
			defer removeLostChannelCapacityOwner(channelID)
		}
		logChannelCapacityRedisError(diagnosticCtx, channelID, channelCapacityReleasePhase, errorClass)
		for {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			commandTimeout := min(channelCapacityRedisTimeout, remaining)
			ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
			keys := []string{key}
			if includePool && poolKey != "" {
				keys = append(keys, poolKey)
			}
			if includeMarker && markerKey != "" {
				keys = append(keys, markerKey)
			}
			_, ownerErr := channelCapacityReleaseScript.Run(ctx, client, keys, owners...).Result()
			cancel()
			if ownerErr == nil {
				notifyCtx, notifyCancel := context.WithTimeout(context.Background(), min(channelCapacityTelemetryTimeout, remaining))
				_ = client.Publish(notifyCtx, channelWaitNotifications, "release").Err()
				notifyCancel()
				return
			}
			remaining = time.Until(deadline)
			if remaining <= 0 {
				return
			}
			timer := time.NewTimer(min(channelCapacityReleaseRetryInterval, remaining))
			<-timer.C
		}
	}()
	return true
}

// scheduleImmediateOwnerCleanup retries removing a standalone owner whose
// admission reply was ambiguous and whose first removal failed. The original
// owner is the only member touched; admission is never replayed.
func (l *ChannelCapacityLease) scheduleImmediateOwnerCleanup(errorClass string) bool {
	if l.client == nil {
		return false
	}
	if !l.releaseRetryStarted.CompareAndSwap(false, true) {
		return false
	}
	client, key, owner, channelID := l.client, l.key, l.owner, l.channelID
	deadline := time.Now().Add(channelCapacityLeaseTTL)
	if expiry := l.leaseExpiry.Load(); expiry > 0 {
		if confirmedExpiry := time.Unix(0, expiry); confirmedExpiry.After(deadline) {
			deadline = confirmedExpiry
		}
	}
	if !deadline.After(time.Now()) {
		return false
	}
	logChannelCapacityRedisError(l.control, channelID, channelCapacityReleasePhase, errorClass)
	go func() {
		for {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), min(channelCapacityRedisTimeout, remaining))
			_, ownerErr := channelCapacityReleaseScript.Run(ctx, client, []string{key}, owner).Result()
			cancel()
			if ownerErr == nil {
				notifyCtx, notifyCancel := context.WithTimeout(context.Background(), channelCapacityTelemetryTimeout)
				_ = client.Publish(notifyCtx, channelWaitNotifications, "release").Err()
				notifyCancel()
				return
			}
			remaining = time.Until(deadline)
			if remaining <= 0 {
				return
			}
			timer := time.NewTimer(min(channelCapacityReleaseRetryInterval, remaining))
			<-timer.C
		}
	}()
	return true
}

// maintainUnlimited keeps a live owner's shared entries fresh. A failed initial
// registration retries immediately; an already registered owner waits for its
// renewal deadline instead of writing twice at admission. A coordinator failure
// never cancels the traffic.
func (l *ChannelCapacityLease) maintainUnlimited() {
	defer close(l.done)
	l.telemetryMu.Lock()
	delay := time.Duration(0)
	if l.telemetryRegistered {
		delay = channelCapacityLeaseTTL / 3
	}
	l.telemetryMu.Unlock()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-l.control.Done():
			return
		case <-timer.C:
			healthy := l.refreshUnlimited()
			delay = channelCapacityTelemetryRetry
			if healthy {
				delay = channelCapacityLeaseTTL / 3
			}
			timer.Reset(delay)
		}
	}
}

// refreshUnlimited renews the owner entry, re-registers a live owner after a
// coordinator interruption, and keeps the incomplete marker aligned with it.
// Coordinator errors only publish the marker; they never cancel the traffic.
func (l *ChannelCapacityLease) refreshUnlimited() bool {
	ctx, cancel := context.WithTimeout(l.control, channelCapacityTelemetryTimeout)
	defer cancel()
	if l.poolPolicy != nil {
		started := time.Now()
		counted, err := channelPoolTelemetryScript.Run(ctx, l.client, []string{l.key, channelCapacityControlKey(l.channelID)}, l.owner, channelCapacityLeaseTTL.Milliseconds(), channelPoolPolicies.bootID).Int()
		if err == nil && counted == -1 {
			l.cancel(channelCapacityError(types.ErrorCodeChannelCapacityUnavailable))
			return false
		}
		if err == nil && counted == 1 {
			l.leaseExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
			l.telemetryMu.Lock()
			l.telemetryRegistered = true
			marked := l.telemetryMarker
			l.telemetryMu.Unlock()
			return l.reconcileTelemetry(marked)
		}
		l.markTelemetryLost()
		if l.publishTelemetryMarker() == nil {
			l.telemetryMu.Lock()
			l.telemetryMarker = true
			l.telemetryMu.Unlock()
		}
		return false
	}
	l.telemetryMu.Lock()
	registered, marked, attributed := l.telemetryRegistered, l.telemetryMarker, l.attributedOwner
	l.telemetryMu.Unlock()

	if registered {
		renewalStarted := time.Now()
		renewed, err := channelCapacityRenewScript.Run(ctx, l.client, []string{l.key}, l.owner, channelCapacityLeaseTTL.Milliseconds(), attributed).Int()
		if err == nil && renewed == 1 {
			l.leaseExpiry.Store(renewalStarted.Add(channelCapacityLeaseTTL).UnixNano())
			return l.reconcileTelemetry(marked)
		}
		// The entry is gone or unreachable: this owner is no longer counted.
		l.telemetryMu.Lock()
		l.telemetryRegistered = false
		l.telemetryMu.Unlock()
	}
	// Re-register the still-running owner. A released lease has already
	// stopped this loop, so a drained owner is never resurrected.
	member := l.owner
	if attributed != "" {
		member = attributed
	}
	registrationStarted := time.Now()
	var counted int
	var err error
	if claimErr := ensureChannelCapacityNodeClaimed(ctx, l.client); claimErr != nil {
		err = claimErr
	} else {
		counted, err = channelCapacityCountAdmitScript.Run(ctx, l.client, []string{l.key}, member, channelCapacityLeaseTTL.Milliseconds()).Int()
	}
	if err == nil && counted == 1 {
		l.leaseExpiry.Store(registrationStarted.Add(channelCapacityLeaseTTL).UnixNano())
		l.telemetryMu.Lock()
		l.telemetryRegistered = true
		l.telemetryMu.Unlock()
		return l.reconcileTelemetry(marked)
	}
	// Both the renewal and the re-registration failed, so this live attempt is
	// outside the shared count. Record it locally as well as in the shared
	// marker: the local record still makes this gateway's sample unavailable
	// when the marker itself cannot be written.
	l.markTelemetryLost()
	if err := l.publishTelemetryMarker(); err != nil {
		return false
	}
	l.telemetryMu.Lock()
	l.telemetryMarker = true
	l.telemetryMu.Unlock()
	return false
}

// markTelemetryLost records once that a live owner is missing from the shared
// count, so the local sampler stops reporting a complete-looking number.
func (l *ChannelCapacityLease) markTelemetryLost() {
	l.telemetryMu.Lock()
	first := !l.telemetryLost
	l.telemetryLost = true
	l.telemetryMu.Unlock()
	if first {
		addLostChannelCapacityOwner(l.channelID)
	}
}

// reconcileTelemetry runs after the owner entry is live again: the shared
// marker and the local lost-owner record are cleared with independent bounded
// contexts, so an expired probe context cannot leave a false incomplete state.
func (l *ChannelCapacityLease) reconcileTelemetry(marked bool) bool {
	if marked {
		clearCtx, clearCancel := context.WithTimeout(context.Background(), channelCapacityMarkerTimeout)
		_, err := channelCapacityReleaseScript.Run(clearCtx, l.client, []string{l.markerKey}, l.redisOwnerMembers()...).Result()
		clearCancel()
		if err != nil {
			return false
		}
		l.telemetryMu.Lock()
		l.telemetryMarker = false
		l.telemetryMu.Unlock()
	}
	l.telemetryMu.Lock()
	lost := l.telemetryLost
	l.telemetryLost = false
	l.telemetryMu.Unlock()
	if lost {
		removeLostChannelCapacityOwner(l.channelID)
	}
	return true
}

func acquireRedisChannelCapacity(ctx context.Context, client *redis.Client, channelID, limit int) (*ChannelCapacityLease, *types.NewAPIError) {
	return acquireRedisChannelCapacityForEntry(ctx, client, channelID, limit, 0)
}

func acquireRedisChannelCapacityForEntry(ctx context.Context, client *redis.Client, channelID, limit int, entryID int64) (*ChannelCapacityLease, *types.NewAPIError) {
	key := channelCapacityKey(channelID)
	owner := channelCapacityOwner(entryID)
	acquireStarted := time.Now()
	commandCtx, cancel := context.WithTimeout(ctx, channelCapacityAdmissionTimeout())
	// A superseded boot must fail closed instead of clearing another
	// generation's identical-looking owner token.
	if claimErr := ensureChannelCapacityNodeClaimed(commandCtx, client); claimErr != nil {
		cancel()
		if ctx.Err() == nil {
			logChannelCapacityRedisError(ctx, channelID, channelCapacityAdmissionPhase, channelCapacityRedisErrorClass(claimErr))
		}
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	admitted, err := channelCapacityAcquireScript.Run(commandCtx, client, []string{key, channelWaitQueueKey(channelID), channelWaitGlobalKey}, limit, owner, channelCapacityLeaseTTL.Milliseconds()).Int()
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			logChannelCapacityRedisError(ctx, channelID, channelCapacityAdmissionPhase, channelCapacityRedisErrorClass(err))
		}
		// The result of a timed-out write is ambiguous. Remove this token
		// only; expiration also bounds cleanup if Redis is still unavailable.
		// A failed removal is retried under the original owner, never replayed.
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), channelCapacityAdmissionCleanupTimeout)
		_, cleanupErr := channelCapacityReleaseScript.Run(cleanupCtx, client, []string{key}, owner).Result()
		cleanupCancel()
		if cleanupErr != nil {
			retry := &ChannelCapacityLease{client: client, key: key, channelID: channelID, owner: owner}
			retry.leaseExpiry.Store(acquireStarted.Add(channelCapacityLeaseTTL).UnixNano())
			retry.scheduleImmediateOwnerCleanup(channelCapacityRedisErrorClass(err))
		}
		return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
	}
	if admitted != 1 {
		if admitted < 0 {
			return nil, channelCapacityError(types.ErrorCodeChannelCapacityUnavailable)
		}
		return nil, channelCapacityError(types.ErrorCodeChannelCapacitySaturated)
	}
	lease := newChannelCapacityLease(ctx, channelID)
	lease.trackKey(entryID)
	// Shadow the admitted holder in one critical section so a local sample of
	// this process still sees it when the shared read fails or is incomplete:
	// one channel total, one Key attribution and one unpooled directActive
	// slot (the legacy channel path always holds the shared channel pool).
	localChannelCapacity.Lock()
	localChannelPools.Lock()
	localChannelCapacity.active[channelID]++
	lease.localTotal = true
	localChannelPools.admitLocked(channelID, nil, nil)
	lease.localDirect = true
	if entryID > 0 {
		trackKeyLocked(channelID, entryID)
		lease.localKey = true
	}
	localChannelPools.Unlock()
	localChannelCapacity.Unlock()
	lease.client, lease.key, lease.owner, lease.done = client, key, owner, make(chan struct{})
	lease.leaseExpiry.Store(acquireStarted.Add(channelCapacityLeaseTTL).UnixNano())
	go lease.maintain()
	return lease, nil
}

func (l *ChannelCapacityLease) renewalDeadline() time.Time {
	deadline := l.leaseExpiry.Load()
	if l.waitProbeOwner != "" && !l.waitProbeAvailable.Load() {
		deadline = min(deadline, l.probeExpiry.Load())
	}
	return time.Unix(0, deadline)
}

// Cancel upstream ownership before logging: observability must not delay the
// fail-closed signal when an owner expires or the coordinator is unavailable.
func (l *ChannelCapacityLease) failCoordination(phase channelCapacityPhase, errorClass string) bool {
	if l.control.Err() != nil {
		return false
	}
	diagnosticCtx := channelCapacityDiagnosticContext(l.control)
	l.cancel(channelCapacityError(types.ErrorCodeChannelCapacityUnavailable))
	logChannelCapacityRedisError(diagnosticCtx, l.channelID, phase, errorClass)
	return false
}

// An ambiguous renewal does not extend the confirmed ownership deadline. A
// transient coordinator failure can be retried only inside that deadline.
func (l *ChannelCapacityLease) retryRenewal(phase channelCapacityPhase, err error) bool {
	if l.control.Err() != nil {
		return false
	}
	errorClass := channelCapacityRedisErrorClass(err)
	if errors.Is(err, redis.ErrClosed) || channelCapacityRenewalTimeout(l.renewalDeadline(), channelCapacityAdmissionTimeout()) <= 0 {
		return l.failCoordination(phase, errorClass)
	}
	logChannelCapacityRedisError(l.control, l.channelID, phase, errorClass)
	if channelCapacityRenewalTimeout(l.renewalDeadline(), channelCapacityAdmissionTimeout()) <= 0 {
		return l.failCoordination(phase, "ownership_deadline")
	}
	l.renewalRetry.Store(true)
	return true
}

func (l *ChannelCapacityLease) renew() bool {
	l.telemetryMu.Lock()
	defer l.telemetryMu.Unlock()
	timeout := channelCapacityAdmissionTimeout()
	commandTimeout := channelCapacityRenewalTimeout(l.renewalDeadline(), timeout)
	if commandTimeout <= 0 {
		phase := channelCapacityRenewalPhase
		if l.waitProbeOwner != "" && !l.waitProbeAvailable.Load() && l.probeExpiry.Load() <= l.leaseExpiry.Load() {
			phase = channelCapacityProbeRenewalPhase
		}
		return l.failCoordination(phase, "ownership_deadline")
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(l.control, commandTimeout)
	var renewed int
	var err error
	if l.pool != nil {
		renewed, err = channelPoolRenewScript.Run(ctx, l.client, []string{l.key, l.poolKey, channelCapacityControlKey(l.channelID)}, l.owner, channelCapacityLeaseTTL.Milliseconds(), channelPoolPolicies.bootID).Int()
	} else {
		renewed, err = channelCapacityRenewScript.Run(ctx, l.client, []string{l.key}, l.owner, channelCapacityLeaseTTL.Milliseconds(), l.attributedOwner).Int()
	}
	cancel()
	if err != nil {
		return l.retryRenewal(channelCapacityRenewalPhase, err)
	}
	if renewed != 1 {
		return l.failCoordination(channelCapacityRenewalPhase, "owner_missing_or_expired")
	}
	if channelCapacityRenewalTimeout(l.renewalDeadline(), timeout) <= 0 {
		return l.failCoordination(channelCapacityRenewalPhase, "ownership_deadline")
	}
	l.leaseExpiry.Store(started.Add(channelCapacityLeaseTTL).UnixNano())
	if l.waitProbeOwner != "" && !l.waitProbeAvailable.Load() {
		probeTimeout := channelCapacityRenewalTimeout(l.renewalDeadline(), timeout)
		if probeTimeout <= 0 {
			return l.failCoordination(channelCapacityProbeRenewalPhase, "ownership_deadline")
		}
		probeStarted := time.Now()
		probeCtx, probeCancel := context.WithTimeout(l.control, probeTimeout)
		probeRenewed, probeErr := channelWaitProbeRenewScript.Run(probeCtx, l.client, []string{l.waitBusyRedisKey()}, l.waitProbeOwner, channelCapacityLeaseTTL.Milliseconds()).Int()
		probeCancel()
		if probeErr != nil && !l.waitProbeAvailable.Load() {
			return l.retryRenewal(channelCapacityProbeRenewalPhase, probeErr)
		}
		if !l.waitProbeAvailable.Load() {
			if probeRenewed != 1 {
				return l.failCoordination(channelCapacityProbeRenewalPhase, "owner_missing_or_expired")
			}
			if channelCapacityRenewalTimeout(l.renewalDeadline(), timeout) <= 0 {
				return l.failCoordination(channelCapacityProbeRenewalPhase, "ownership_deadline")
			}
			l.probeExpiry.Store(probeStarted.Add(channelCapacityLeaseTTL).UnixNano())
		}
	}
	l.renewalRetry.Store(false)
	return true
}

func (l *ChannelCapacityLease) maintain() {
	defer close(l.done)
	delay := channelCapacityRenewalTimeout(l.renewalDeadline(), channelCapacityLeaseTTL/3)
	timer := time.NewTimer(max(0, delay))
	defer timer.Stop()
	for {
		select {
		case <-l.control.Done():
			return
		case <-timer.C:
			if !l.renew() {
				return
			}
			delay = channelCapacityLeaseTTL / 3
			if l.renewalRetry.Swap(false) {
				delay = time.Second
			}
			// Never sleep beyond the last confirmed lease/probe deadline. The
			// next renewal fails closed before another gateway can reuse it.
			delay = channelCapacityRenewalTimeout(l.renewalDeadline(), delay)
			timer.Reset(max(0, delay))
		}
	}
}

func AcquireRequestChannelCapacity(c *gin.Context, channelID int) (*ChannelCapacityLease, *types.NewAPIError) {
	settings, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	lease, err := AcquireSelectedChannelCapacity(c.Request.Context(), c, channelID, settings)
	if IsChannelCapacityError(err) {
		key := i18n.MsgChannelCapacitySaturated
		if err.GetErrorCode() == types.ErrorCodeChannelCapacityUnavailable {
			key = i18n.MsgChannelCapacityUnavailable
		} else if err.GetErrorCode() == types.ErrorCodeChannelCapacityQueueFull {
			key = i18n.MsgChannelCapacityQueueFull
		} else if err.GetErrorCode() == types.ErrorCodeChannelCapacityWaitTimeout {
			key = i18n.MsgChannelCapacityWaitTimeout
		}
		err.SetMessage(i18n.T(c, key))
	}
	return lease, err
}

// RetryChannelAdmission excludes a capacity-rejected candidate without recording an
// upstream failure or consuming the upstream retry budget. Pins and strict
// sessions keep their routing boundary even when no upstream call was made.
func RetryChannelAdmission(c *gin.Context, channelID int, err *types.NewAPIError, retry *RetryParam) bool {
	if !IsChannelCapacityError(err) {
		return false
	}
	state := RequestPolicy(c)
	decision := PolicyDecision{Action: "stop", Reason: string(err.GetErrorCode()), Source: "capacity"}
	_, pinned, _ := GetChannelConstraints(c).ResolvedPin()
	if channelID > 0 && c.Request != nil && c.Request.Context().Err() == nil && !pinned && !ShouldSkipRetryAfterChannelAffinityFailure(c) && state.SessionMode != "strict" && !c.Writer.Written() {
		rejected := state.CapacityRejectedChannelIDs
		if !slices.Contains(rejected, channelID) {
			state.CapacityRejectedChannelIDs = append(rejected, channelID)
			if err.GetErrorCode() == types.ErrorCodeChannelCapacitySaturated && !slices.Contains(state.SaturatedChannelIDs, channelID) {
				state.SaturatedChannelIDs = append(state.SaturatedChannelIDs, channelID)
			}
			// Auto selection may have prepared the NEXT retry's group before
			// admission (including the initial middleware selection). A rejected
			// candidate did not use that retry: exhaust its actual group first.
			retry.restoreUnusedAutoGroupAttempt(c, channelID, state.selectedAutoGroupRetry)
			decision.Action = "select"
		}
	}
	state.AddEvent(PolicyEvent{ChannelID: channelID, Status: err.StatusCode, ErrorCode: string(err.GetErrorCode()), ErrorSource: "local", Decision: decision, Health: "unchanged"})
	return decision.Action == "select"
}
