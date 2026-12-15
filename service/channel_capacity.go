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
	"strings"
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

const (
	channelCapacityLeaseTTL                = 30 * time.Second
	channelCapacityRedisTimeout            = 2 * time.Second
	channelCapacityTelemetryTimeout        = 500 * time.Millisecond
	channelCapacityTelemetryRetry          = 2 * time.Second
	channelCapacityMarkerTTL               = channelCapacityLeaseTTL
	channelCapacityMarkerTimeout           = channelCapacityTelemetryTimeout / 2
	channelCapacityAdmissionTimeoutEnv     = "CHANNEL_CAPACITY_ADMISSION_TIMEOUT_MS"
	channelCapacityAdmissionTimeoutDefault = 3000
	channelCapacityAdmissionTimeoutMin     = 250
	channelCapacityAdmissionTimeoutMax     = 10000
	channelCapacityAdmissionCleanupTimeout = 250 * time.Millisecond
	channelCapacityRenewalSafetyMargin     = time.Second
	channelCapacityRedisErrorLogInterval   = time.Minute
	channelCapacityReleaseRetryInterval    = time.Second
	channelCapacityEpochKey                = "new-api:capacity:{leases}:epoch:v3"
	channelCapacityOwnersKey               = "new-api:capacity:{leases}:owners:v3"
	channelCapacityIncompleteKey           = "new-api:capacity:{leases}:incomplete:v3"
)

var channelCapacityTelemetryState = struct {
	sync.Mutex
	active     map[int]map[int64]int
	lostOwners map[int]int
}{
	active:     make(map[int]map[int64]int),
	lostOwners: make(map[int]int),
}

func channelCapacityTrackEntry(channelID int, entryID int64) {
	if entryID <= 0 {
		return
	}
	channelCapacityTelemetryState.Lock()
	entries := channelCapacityTelemetryState.active[channelID]
	if entries == nil {
		entries = make(map[int64]int)
		channelCapacityTelemetryState.active[channelID] = entries
	}
	entries[entryID]++
	channelCapacityTelemetryState.Unlock()
}

func channelCapacityReleaseEntry(channelID int, entryID int64) {
	if entryID <= 0 {
		return
	}
	channelCapacityTelemetryState.Lock()
	entries := channelCapacityTelemetryState.active[channelID]
	if remaining := entries[entryID] - 1; remaining > 0 {
		entries[entryID] = remaining
	} else {
		delete(entries, entryID)
	}
	if len(entries) == 0 {
		delete(channelCapacityTelemetryState.active, channelID)
	}
	channelCapacityTelemetryState.Unlock()
}

func channelCapacityMarkLostOwner(channelID int) {
	channelCapacityTelemetryState.Lock()
	channelCapacityTelemetryState.lostOwners[channelID]++
	channelCapacityTelemetryState.Unlock()
}

func channelCapacityClearLostOwner(channelID int) {
	channelCapacityTelemetryState.Lock()
	if remaining := channelCapacityTelemetryState.lostOwners[channelID] - 1; remaining > 0 {
		channelCapacityTelemetryState.lostOwners[channelID] = remaining
	} else {
		delete(channelCapacityTelemetryState.lostOwners, channelID)
	}
	channelCapacityTelemetryState.Unlock()
}

func channelCapacityHasLostOwner(channelID int) bool {
	channelCapacityTelemetryState.Lock()
	defer channelCapacityTelemetryState.Unlock()
	return channelCapacityTelemetryState.lostOwners[channelID] > 0
}

func channelCapacityLocalEntries(channelIDs []int) map[int][]int64 {
	channelCapacityTelemetryState.Lock()
	defer channelCapacityTelemetryState.Unlock()
	entries := make(map[int][]int64, len(channelIDs))
	for _, channelID := range channelIDs {
		for entryID := range channelCapacityTelemetryState.active[channelID] {
			entries[channelID] = append(entries[channelID], entryID)
		}
	}
	return entries
}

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

func channelCapacityAdmissionTimeout() time.Duration {
	milliseconds := common.GetEnvOrDefault(channelCapacityAdmissionTimeoutEnv, channelCapacityAdmissionTimeoutDefault)
	return time.Duration(max(channelCapacityAdmissionTimeoutMin, min(channelCapacityAdmissionTimeoutMax, milliseconds))) * time.Millisecond
}

func channelCapacityEnforcementEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("CHANNEL_CAPACITY_ENFORCEMENT")), "off")
}

func channelCapacityRedisErrorClass(err error) string {
	switch {
	case err == nil:
		return "invalid_response"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, net.ErrClosed), errors.Is(err, redis.ErrClosed), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "network"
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
	var redisError redis.Error
	if errors.As(err, &redisError) {
		return "redis_server"
	}
	return "redis_command"
}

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
		if char != '-' && char != '_' && (char < '0' || char > '9') && (char < 'A' || char > 'Z') && (char < 'a' || char > 'z') {
			return background
		}
	}
	return context.WithValue(background, common.RequestIdKey, requestID)
}

func logChannelCapacityRedisError(ctx context.Context, channelID int, phase channelCapacityPhase, errorClass string) {
	if errorClass == "canceled" || ctx != nil && ctx.Err() != nil {
		return
	}
	now := time.Now()
	failure := channelCapacityRedisFailure{channelID, phase, errorClass}
	channelCapacityRedisErrorLog.Lock()
	if now.Sub(channelCapacityRedisErrorLog.lastByFailure[failure]) < channelCapacityRedisErrorLogInterval {
		channelCapacityRedisErrorLog.Unlock()
		return
	}
	for key, logged := range channelCapacityRedisErrorLog.lastByFailure {
		if now.Sub(logged) >= channelCapacityRedisErrorLogInterval {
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

// One canonical member owns every resource of an attempt. Account IDs are
// global: the same account bound to different channels competes in this set.
func channelCapacityKey(_ int) string       { return channelCapacityOwnersKey }
func channelCapacityMarkerKey(_ int) string { return channelCapacityIncompleteKey }
func channelCapacityOwner(entryID int64) string {
	return fmt.Sprintf("%s|%d", uuid.NewString(), max(0, entryID))
}

// IDs are compared as decimal strings, including int64 allocation IDs >2^53.
// Redis TIME is the only occupancy clock. Local monotonic time only bounds how
// long a finite owner can continue without a confirmed renewal.
const channelCapacityPoolLua = `
local clock=redis.call('TIME')
local now=clock[1]*1000+math.floor(clock[2]/1000)
local function identity(owner)
  return string.match(owner,'^(%d+):(-?%d+):(%d+):[^|]+|(%d+)$')
end
local function counts(key,channel,pool,account)
  local channelCount,accountCount=0,0
  for _,owner in ipairs(redis.call('ZRANGEBYSCORE',key,'('..now,'+inf')) do
    local ch,p,a=identity(owner)
    if ch==channel and p==pool then channelCount=channelCount+1 end
    if account~='0' and a==account then accountCount=accountCount+1 end
  end
  return channelCount,accountCount
end
local function recovered(epoch,ttl)
  local info=redis.pcall('INFO','server')
  if type(info)~='string' then info='' end
  local run=string.match(info,'run_id:([^\r\n]+)') or ''
  local uptime=tonumber(string.match(info,'uptime_in_seconds:(%d+)') or '0') or 0
  local saved=redis.call('HMGET',epoch,'run_id','ready_at')
  if not saved[1] or saved[1]~=run then
    local ready=now+math.max(0,ttl-uptime*1000)
    redis.call('HSET',epoch,'run_id',run,'ready_at',ready)
    redis.call('PEXPIRE',epoch,ttl)
    return now>=ready
  end
  redis.call('PEXPIRE',epoch,ttl)
  return now>=tonumber(saved[2] or '0')
end
local function head(queue,active)
  local ticket=redis.call('ZRANGE',queue,0,0)[1]
  while ticket do
    local live=tonumber(redis.call('ZSCORE',active,ticket) or '0')
    if live>now then return ticket end
    redis.call('ZREM',queue,ticket)
    ticket=redis.call('ZRANGE',queue,0,0)[1]
  end
  return nil
end
`

// {status, refused resource (1 channel / 2 account), channel count,
// account count, Redis time}. Replay confirms the same owner without renewal.
var channelCapacityAcquireScript = redis.NewScript(channelCapacityPoolLua + `
local owner,ttl=ARGV[2],tonumber(ARGV[3])
local channel,pool,account=identity(owner)
if not channel then return {-4,0,0,0,now} end
redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now)
local current,accountCurrent=counts(KEYS[1],channel,pool,account)
local expiry=tonumber(redis.call('ZSCORE',KEYS[1],owner) or '0')
if expiry>now then return {1,0,current,accountCurrent,now} end
if redis.call('EXISTS',KEYS[6])==1 then return {-4,0,current,accountCurrent,now} end
local limit,accountLimit=tonumber(ARGV[1]),tonumber(ARGV[4] or '0')
if (limit>0 or accountLimit>0) and not recovered(KEYS[2],ttl) then return {-2,0,current,accountCurrent,now} end
if limit>0 and current>=limit then return {0,1,current,accountCurrent,now} end
if accountLimit>0 and accountCurrent>=accountLimit then return {0,2,current,accountCurrent,now} end
if ARGV[5]=='1' and (head(KEYS[3],KEYS[4]) or (account~='0' and head(KEYS[5],KEYS[4]))) then return {-3,0,current,accountCurrent,now} end
redis.call('ZADD',KEYS[1],now+ttl,owner)
redis.call('PEXPIRE',KEYS[1],ttl)
redis.call('SET',KEYS[6],owner,'PX',ttl)
return {1,0,current+1,accountCurrent+1,now}
`)

var channelCapacityCountAdmitScript = redis.NewScript(channelCapacityPoolLua + `
local owner,ttl=ARGV[1],tonumber(ARGV[2])
local attributed=ARGV[3] or ''
redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now)
-- Attribution renames the canonical member in place. A telemetry refresh reuses
-- that name so the same attempt is never counted twice; after the expiry sweep
-- above, a member that is still present is live.
local target=owner
if attributed~='' and redis.call('ZSCORE',KEYS[1],attributed) then target=attributed end
redis.call('ZADD',KEYS[1],now+ttl,target)
if target~=owner then redis.call('ZREM',KEYS[1],owner) end
redis.call('PEXPIRE',KEYS[1],ttl)
return 1
`)

// Probe and the complete resource vector renew atomically or not at all.
var channelCapacityRenewScript = redis.NewScript(channelCapacityPoolLua + `
local owner=ARGV[1]
local expiry=redis.call('ZSCORE',KEYS[1],owner)
if not expiry and ARGV[3] and ARGV[3]~='' then owner=ARGV[3]; expiry=redis.call('ZSCORE',KEYS[1],owner) end
if not expiry or tonumber(expiry)<=now then return 0 end
if #KEYS>1 and ARGV[4] and ARGV[4]~='' then
  local gate=redis.call('HMGET',KEYS[2],'probe','probe_until')
  if gate[1]~=ARGV[4] or (tonumber(gate[2]) or 0)<=now then return -1 end
  redis.call('HSET',KEYS[2],'probe_until',now+tonumber(ARGV[2]))
  redis.call('PEXPIRE',KEYS[2],ARGV[2])
end
redis.call('ZADD',KEYS[1],now+tonumber(ARGV[2]),owner)
redis.call('PEXPIRE',KEYS[1],ARGV[2])
return 1
`)

var channelCapacityAttributeKeyScript = redis.NewScript(channelCapacityPoolLua + `
local expiry=redis.call('ZSCORE',KEYS[1],ARGV[1])
if not expiry then
  local attributed=redis.call('ZSCORE',KEYS[1],ARGV[2])
  if attributed and tonumber(attributed)>now then return 1 end
  return 0
end
if tonumber(expiry)<=now then return 0 end
redis.call('ZADD',KEYS[1],expiry,ARGV[2]); redis.call('ZREM',KEYS[1],ARGV[1])
return 1
`)
var channelCapacityMarkerScript = redis.NewScript(channelCapacityPoolLua + `
redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now)
redis.call('ZADD',KEYS[1],now+tonumber(ARGV[2]),ARGV[1]); redis.call('PEXPIRE',KEYS[1],ARGV[2]); return 1
`)

type channelCapacityContextKey struct{}
type channelCapacityUnlimitedKey struct{}

type ChannelCapacityLease struct {
	ctx                     context.Context
	control                 context.Context
	cancel                  context.CancelCauseFunc
	once                    sync.Once
	channelID               int
	entryID                 int64
	accountID               int
	limit                   int
	accountLimit            int
	pool                    *channelCapacityPool
	poolKey                 string
	client                  *redis.Client
	key                     string
	owner                   string
	done                    chan struct{}
	unlimited               bool
	handleMu                sync.Mutex
	handles                 int
	drained                 bool
	keyAttributionAttempted bool
	telemetryMu             sync.Mutex
	attributedOwner         string
	telemetryRegistered     bool
	telemetryMarker         bool
	telemetryLost           bool
	markerKey               string
	waitCoordinator         *channelWaitCoordinator
	waitProbeOwner          string
	waitBusyKey             string
	waitProbeAvailable      atomic.Bool
	releaseRetryStarted     atomic.Bool
	releaseCleanupDone      chan struct{}
	// This time.Time retains its monotonic component. It is a conservative
	// cancellation budget, never a replacement for Redis TIME lease expiry.
	budgetMu      sync.Mutex
	renewalBudget time.Time
	renewalRetry  atomic.Bool
	// Compatibility observations for existing fixtures; never admission inputs.
	leaseExpiry atomic.Int64
	probeExpiry atomic.Int64
}

func newChannelCapacityLease(parent context.Context, channelID int) *ChannelCapacityLease {
	control, cancelControl := context.WithCancelCause(channelCapacityDiagnosticContext(parent))
	bound, cancelRequest := context.WithCancelCause(parent)
	lease := &ChannelCapacityLease{control: control, channelID: channelID, handles: 1, renewalBudget: time.Now().Add(channelCapacityLeaseTTL), cancel: func(cause error) { cancelControl(cause); cancelRequest(cause) }}
	bound = context.WithValue(bound, channelCapacityUnlimitedKey{}, (*ChannelCapacityLease)(nil))
	lease.ctx = context.WithValue(bound, channelCapacityContextKey{}, lease)
	return lease
}
func (l *ChannelCapacityLease) Context() context.Context { return l.ctx }
func (l *ChannelCapacityLease) Err() *types.NewAPIError {
	if l == nil || l.control == nil {
		return nil
	}
	var apiErr *types.NewAPIError
	if errors.As(context.Cause(l.control), &apiErr) && IsChannelCapacityError(apiErr) {
		return apiErr
	}
	return nil
}

func WithChannelCapacityCancellation(ctx context.Context) (context.Context, context.CancelFunc) {
	lease, _ := ctx.Value(channelCapacityContextKey{}).(*ChannelCapacityLease)
	if lease == nil {
		lease, _ = ctx.Value(channelCapacityUnlimitedKey{}).(*ChannelCapacityLease)
	}
	if lease == nil {
		return ctx, func() {}
	}
	lease.handleMu.Lock()
	if lease.drained {
		lease.handleMu.Unlock()
		return ctx, func() {}
	}
	lease.handles++
	lease.handleMu.Unlock()
	bound, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(lease.control, func() { cancel(context.Cause(lease.control)) })
	if cause := context.Cause(lease.control); cause != nil {
		cancel(cause)
	}
	var once sync.Once
	return bound, func() { once.Do(func() { stop(); cancel(context.Canceled); lease.releaseCountingHandle() }) }
}

// RetainChannelCapacityHandle takes one additional counting handle on the lease
// bound to ctx. Every successful call must be released exactly once; the owner
// stays counted until the last handle is released.
func RetainChannelCapacityHandle(ctx context.Context) (context.Context, context.CancelFunc) {
	// Keep the supplied lifetime (which may deliberately be detached from the
	// client) while binding it to the exact same owner's cancellation.
	return WithChannelCapacityCancellation(ctx)
}

func (l *ChannelCapacityLease) retainCountingHandle() context.CancelFunc {
	_, release := WithChannelCapacityCancellation(l.ctx)
	return release
}
func (l *ChannelCapacityLease) trackKey(entryID int64) {
	if l.entryID == 0 && entryID > 0 {
		l.entryID = entryID
		channelCapacityTrackEntry(l.channelID, entryID)
	}
}
func (l *ChannelCapacityLease) releaseKey() {
	channelCapacityReleaseEntry(l.channelID, l.entryID)
}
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
	l.once.Do(l.releaseCountingHandle)
}
func (l *ChannelCapacityLease) redisOwnerMembers() []any {
	l.telemetryMu.Lock()
	defer l.telemetryMu.Unlock()
	owners := []any{l.owner}
	if l.attributedOwner != "" {
		owners = append(owners, l.attributedOwner)
	}
	return owners
}
func (l *ChannelCapacityLease) releaseUnlimited() {
	l.cancel(context.Canceled)
	if l.done != nil {
		<-l.done
	}
	defer l.releaseWaitProbe()
	defer l.releaseKey()
	if l.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), channelCapacityTelemetryTimeout)
	err := l.client.ZRem(ctx, l.key, l.redisOwnerMembers()...).Err()
	if l.markerKey != "" {
		if markerErr := l.client.ZRem(ctx, l.markerKey, l.owner).Err(); err == nil {
			err = markerErr
		}
	}
	cancel()
	l.telemetryMu.Lock()
	lost := l.telemetryLost
	l.telemetryMu.Unlock()
	if err != nil {
		l.scheduleReleaseCleanup(true, lost, channelCapacityRedisErrorClass(err))
	} else if lost {
		channelCapacityClearLostOwner(l.channelID)
	}
	notifyCtx, notifyCancel := context.WithTimeout(context.Background(), channelCapacityTelemetryTimeout)
	_ = l.client.Publish(notifyCtx, channelWaitNotifications, "release").Err()
	notifyCancel()
	// The Redis message reaches other nodes; this process still needs its own
	// handoff so a queued waiter is re-dispatched without waiting for the
	// recovery tick.
	notifyChannelWaitRelease(l.client)
}
func (l *ChannelCapacityLease) scheduleReleaseCleanup(includeMarker, clearLostOwner bool, errorClass string) bool {
	if l.client == nil || !l.releaseRetryStarted.CompareAndSwap(false, true) {
		return false
	}
	l.releaseCleanupDone = make(chan struct{})
	client, key, marker, owner, owners := l.client, l.key, l.markerKey, l.owner, l.redisOwnerMembers()
	cleanupDone := l.releaseCleanupDone
	deadline := time.Now().Add(channelCapacityLeaseTTL)
	go func() {
		defer close(cleanupDone)
		if clearLostOwner {
			defer channelCapacityClearLostOwner(l.channelID)
		}
		logChannelCapacityRedisError(l.control, l.channelID, channelCapacityReleasePhase, errorClass)
		for time.Until(deadline) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), channelCapacityTelemetryTimeout)
			err := client.ZRem(ctx, key, owners...).Err()
			if includeMarker && marker != "" {
				if markerErr := client.ZRem(ctx, marker, owner).Err(); err == nil {
					err = markerErr
				}
			}
			if err == nil {
				_ = client.Publish(ctx, channelWaitNotifications, "release").Err()
				notifyChannelWaitRelease(client)
			}
			cancel()
			if err == nil {
				return
			}
			timer := time.NewTimer(min(channelCapacityReleaseRetryInterval, max(0, time.Until(deadline))))
			<-timer.C
		}
	}()
	return true
}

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
	if l.drained || l.entryID > 0 || l.keyAttributionAttempted || l.client == nil {
		return
	}
	l.keyAttributionAttempted = true
	l.telemetryMu.Lock()
	defer l.telemetryMu.Unlock()
	entryStart, _, ok := strings.Cut(l.owner, "|")
	if !ok {
		return
	}
	l.attributedOwner = fmt.Sprintf("%s|%d", entryStart, entryID)
	ctx, cancel := context.WithTimeout(l.control, channelCapacityTelemetryTimeout)
	defer cancel()
	result, err := channelCapacityAttributeKeyScript.Run(ctx, l.client, []string{l.key}, l.owner, l.attributedOwner).Int()
	if err == nil && result == 1 {
		l.trackKey(entryID)
	}
}

func channelCapacityError(code types.ErrorCode) *types.NewAPIError {
	status, message := http.StatusTooManyRequests, i18n.MsgChannelCapacitySaturated
	if code == types.ErrorCodeChannelCapacityUnavailable {
		status, message = http.StatusServiceUnavailable, i18n.MsgChannelCapacityUnavailable
	}
	if code == types.ErrorCodeChannelCapacityQueueFull {
		message = i18n.MsgChannelCapacityQueueFull
	}
	if code == types.ErrorCodeChannelCapacityWaitTimeout {
		message = i18n.MsgChannelCapacityWaitTimeout
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.Translate("", message)), code, status, types.ErrOptionWithSkipRetry())
}

type ChannelCapacityEvidence struct {
	ResourceType string `json:"resource_type"`
	ChannelID    int    `json:"channel_id"`
	PoolID       string `json:"pool_id"`
	LiveCount    *int   `json:"live_count,omitempty"`
	Limit        int    `json:"limit"`
	ErrorClass   string `json:"error_class,omitempty"`
}

func capacityRefusal(ctx context.Context, channelID int, poolID int64, limit int, count *int, class string) *types.NewAPIError {
	return capacityResourceRefusal(ctx, channelID, fmt.Sprint(poolID), "channel_pool", limit, count, class)
}
func capacityResourceRefusal(ctx context.Context, channelID int, poolID, resource string, limit int, count *int, class string) *types.NewAPIError {
	code := types.ErrorCodeChannelCapacitySaturated
	if class != "" {
		code = types.ErrorCodeChannelCapacityUnavailable
	}
	apiErr := channelCapacityError(code)
	evidence := ChannelCapacityEvidence{ResourceType: resource, ChannelID: channelID, PoolID: poolID, LiveCount: count, Limit: limit, ErrorClass: class}
	apiErr.Metadata, _ = common.Marshal(evidence)
	// The base text is a short client-facing sentence; the exact live count and
	// limit are the local refusal evidence, so they belong in the message an
	// administrator reads in the channel test or the relay error log.
	if class != "" {
		apiErr.SetMessage(fmt.Sprintf("%s (error_class=%s)", apiErr.Error(), class))
	} else if count != nil {
		apiErr.SetMessage(fmt.Sprintf("%s (resource_type=%s live_count=%d limit=%d pool_id=%s)", apiErr.Error(), resource, *count, limit, poolID))
	}
	return apiErr
}
func logCapacityRefusal(ctx context.Context, apiErr *types.NewAPIError) {
	var evidence ChannelCapacityEvidence
	if common.Unmarshal(apiErr.Metadata, &evidence) != nil {
		return
	}
	if evidence.ErrorClass != "" {
		logChannelCapacityRedisError(ctx, evidence.ChannelID, channelCapacityAdmissionPhase, evidence.ErrorClass)
		return
	}
	if evidence.LiveCount != nil {
		logger.LogWarn(channelCapacityDiagnosticContext(ctx), common.LogText("channel capacity refused: channel_id=%d resource_type=%s pool_id=%s reason=saturated live_count=%d limit=%d", evidence.ChannelID, evidence.ResourceType, evidence.PoolID, *evidence.LiveCount, evidence.Limit))
	}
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
func AcquireSelectedChannelCapacity(ctx context.Context, c *gin.Context, channelID int, settings dto.ChannelSettings) (*ChannelCapacityLease, *types.NewAPIError) {
	allocation, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if allocation.ChannelID != 0 && allocation.ChannelID != channelID || allocation.EntryID < 0 {
		return nil, types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
	}
	if allocation.EntryID > 0 && allocation.Revision > 0 {
		return AcquireAllocationChannelCapacity(ctx, allocation)
	}
	// An actual saved selection must never silently become an unselected pool.
	if allocation.Revision > 0 {
		return nil, types.NewError(model.ErrChannelKeyEntryRevisionStale, types.ErrorCodeChannelKeyScopeUnsatisfied, types.ErrOptionWithSkipRetry())
	}
	return acquireChannelCapacity(ctx, channelID, settings, selectedChannelCapacityEntryID(c, channelID))
}
func acquireChannelCapacity(ctx context.Context, channelID int, settings dto.ChannelSettings, entryID int64) (*ChannelCapacityLease, *types.NewAPIError) {
	limit := 0
	if settings.MaxConcurrentRequests != nil {
		limit = max(0, *settings.MaxConcurrentRequests)
	}
	return acquireCapacityPool(ctx, common.RDB, channelID, entryID, 0, limit)
}
func acquireRedisChannelCapacity(ctx context.Context, client *redis.Client, channelID, limit int) (*ChannelCapacityLease, *types.NewAPIError) {
	return acquireRedisChannelCapacityForEntry(ctx, client, channelID, limit, 0)
}
func acquireRedisChannelCapacityForEntry(ctx context.Context, client *redis.Client, channelID, limit int, entryID int64) (*ChannelCapacityLease, *types.NewAPIError) {
	return acquireCapacityPool(ctx, client, channelID, entryID, 0, limit)
}

func acquireCapacityPool(ctx context.Context, client *redis.Client, channelID int, entryID, poolID int64, limit int) (*ChannelCapacityLease, *types.NewAPIError) {
	if ctx.Err() != nil {
		return nil, channelWaitContextError(ctx)
	}
	accountID, accountLimit, apiErr := accountCapacityConstraint(ctx, channelID)
	if apiErr != nil {
		logCapacityRefusal(ctx, apiErr)
		return nil, apiErr
	}
	return acquireCapacityResources(ctx, client, channelID, entryID, poolID, limit, accountID, accountLimit)
}

func acquireCapacityResources(ctx context.Context, client *redis.Client, channelID int, entryID, poolID int64, limit, accountID, accountLimit int) (*ChannelCapacityLease, *types.NewAPIError) {
	var apiErr *types.NewAPIError
	enabled := channelCapacityEnforcementEnabled()
	enforce := enabled && (limit > 0 || accountLimit > 0)
	lease := newChannelCapacityLease(ctx, channelID)
	lease.unlimited = !enforce
	lease.trackKey(entryID)
	lease.accountID, lease.limit, lease.accountLimit = accountID, limit, accountLimit
	lease.pool = &channelCapacityPool{channelID: channelID, entryID: poolID}
	lease.key, lease.poolKey = channelCapacityOwnersKey, channelCapacityOwnersKey
	lease.owner = fmt.Sprintf("%d:%d:%d:%s", channelID, poolID, accountID, channelCapacityOwner(entryID))
	lease.markerKey = channelCapacityIncompleteKey
	if !enforce {
		lease.ctx = context.WithValue(lease.ctx, channelCapacityContextKey{}, (*ChannelCapacityLease)(nil))
		lease.ctx = context.WithValue(lease.ctx, channelCapacityUnlimitedKey{}, lease)
	}
	if client == nil {
		if enforce {
			lease.Release()
			apiErr := capacityRefusal(ctx, channelID, poolID, limit, nil, "coordinator_missing")
			logCapacityRefusal(ctx, apiErr)
			return nil, apiErr
		}
		return lease, nil
	}
	lease.client = client
	started := time.Now()
	timeout := channelCapacityAdmissionTimeout()
	if !enforce {
		timeout = channelCapacityTelemetryTimeout
	}
	commandCtx, cancel := context.WithTimeout(ctx, timeout)
	admissionLimit, admissionAccountLimit, queueEnabled := 0, 0, 0
	if enabled {
		admissionLimit, admissionAccountLimit, queueEnabled = limit, accountLimit, 1
	}
	keys := []string{lease.key, channelCapacityEpochKey, channelPoolQueueKey(channelID, poolID), channelWaitGlobalKey, channelAccountQueueKey(accountID), "new-api:capacity:{leases}:admission:" + lease.owner}
	values, err := channelCapacityAcquireScript.Run(commandCtx, client, keys, admissionLimit, lease.owner, channelCapacityLeaseTTL.Milliseconds(), admissionAccountLimit, queueEnabled).Int64Slice()
	cancel()
	if err != nil || len(values) != 5 || values[0] != 1 {
		if !enforce {
			// Unlimited and emergency-off never reject or cancel on telemetry
			// loss. They keep the same resource vector for counting-only retry.
			lease.telemetryLost = true
			lease.done = make(chan struct{})
			go lease.maintainUnlimited()
			return lease, nil
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), channelCapacityAdmissionCleanupTimeout)
		cleanupErr := client.ZRem(cleanupCtx, lease.key, lease.owner).Err()
		cleanupCancel()
		if cleanupErr != nil {
			lease.scheduleReleaseCleanup(false, false, channelCapacityRedisErrorClass(cleanupErr))
		}
		lease.cancel(context.Canceled)
		switch {
		case err != nil:
			apiErr = capacityRefusal(ctx, channelID, poolID, limit, nil, channelCapacityRedisErrorClass(err))
		case len(values) != 5:
			apiErr = capacityRefusal(ctx, channelID, poolID, limit, nil, "invalid_response")
		case values[0] == -2:
			apiErr = capacityRefusal(ctx, channelID, poolID, limit, nil, "redis_recovering")
		case values[0] == -3:
			apiErr = channelCapacityError(types.ErrorCodeChannelCapacityQueueFull)
		case values[0] < 0:
			apiErr = capacityRefusal(ctx, channelID, poolID, limit, nil, "invalid_response")
		case values[1] == 2:
			count := int(values[3])
			apiErr = capacityResourceRefusal(ctx, channelID, fmt.Sprintf("account:%d", accountID), "account", accountLimit, &count, "")
		default:
			count := int(values[2])
			apiErr = capacityRefusal(ctx, channelID, poolID, limit, &count, "")
		}
		logCapacityRefusal(ctx, apiErr)
		return nil, apiErr
	}
	lease.telemetryRegistered = true
	lease.budgetMu.Lock()
	lease.renewalBudget = started.Add(channelCapacityLeaseTTL - channelCapacityRenewalSafetyMargin)
	lease.budgetMu.Unlock()
	lease.done = make(chan struct{})
	if enforce {
		go lease.maintain()
	} else {
		go lease.maintainUnlimited()
	}
	return lease, nil
}
func acquireUnlimitedChannelCapacity(ctx context.Context, channelID int, entryID int64, _ ...func(*ChannelCapacityLease)) *ChannelCapacityLease {
	lease, _ := acquireCapacityPool(ctx, common.RDB, channelID, entryID, 0, 0)
	return lease
}
func (l *ChannelCapacityLease) renewalDeadline() time.Time {
	l.budgetMu.Lock()
	defer l.budgetMu.Unlock()
	return l.renewalBudget
}
func channelCapacityRenewalTimeout(deadline time.Time, timeout time.Duration) time.Duration {
	return max(0, min(timeout, time.Until(deadline)))
}
func (l *ChannelCapacityLease) failCoordination(phase channelCapacityPhase, class string) bool {
	if l.control.Err() != nil {
		return false
	}
	poolID := int64(0)
	if l.pool != nil {
		poolID = l.pool.entryID
	}
	apiErr := capacityRefusal(l.control, l.channelID, poolID, l.limit, nil, class)
	diagnosticCtx := channelCapacityDiagnosticContext(l.control)
	l.cancel(apiErr)
	logChannelCapacityRedisError(diagnosticCtx, l.channelID, phase, class)
	return false
}
func (l *ChannelCapacityLease) renew() bool {
	l.telemetryMu.Lock()
	defer l.telemetryMu.Unlock()
	if l.control.Err() != nil {
		return false
	}
	timeout := channelCapacityRenewalTimeout(l.renewalDeadline(), channelCapacityAdmissionTimeout())
	if timeout <= 0 {
		return l.failCoordination(channelCapacityRenewalPhase, "renewal_budget_exhausted")
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(l.control, timeout)
	keys := []string{l.key}
	probe := ""
	if l.waitProbeOwner != "" && !l.waitProbeAvailable.Load() {
		keys = append(keys, l.waitBusyRedisKey())
		probe = l.waitProbeOwner
	}
	renewed, err := channelCapacityRenewScript.Run(ctx, l.client, keys, l.owner, channelCapacityLeaseTTL.Milliseconds(), l.attributedOwner, probe).Int()
	cancel()
	if err != nil {
		logChannelCapacityRedisError(l.control, l.channelID, channelCapacityRenewalPhase, channelCapacityRedisErrorClass(err))
		if errors.Is(err, redis.ErrClosed) || time.Until(l.renewalDeadline()) <= 0 {
			return l.failCoordination(channelCapacityRenewalPhase, "renewal_budget_exhausted")
		}
		l.renewalRetry.Store(true)
		return true
	}
	if renewed == -1 && l.waitProbeAvailable.Load() {
		// Success can clear the probe while renewal is in flight. Confirm the
		// still-live canonical owner separately; the refused probe renewal did
		// not extend it and cannot extend the local confirmation budget.
		retryCtx, retryCancel := context.WithTimeout(l.control, channelCapacityRenewalTimeout(l.renewalDeadline(), channelCapacityAdmissionTimeout()))
		renewed, err = channelCapacityRenewScript.Run(retryCtx, l.client, []string{l.key}, l.owner, channelCapacityLeaseTTL.Milliseconds(), l.attributedOwner).Int()
		retryCancel()
		if err != nil {
			if errors.Is(err, redis.ErrClosed) || time.Until(l.renewalDeadline()) <= 0 {
				return l.failCoordination(channelCapacityRenewalPhase, "renewal_budget_exhausted")
			}
			l.renewalRetry.Store(true)
			return true
		}
	}
	if renewed == -1 {
		return l.failCoordination(channelCapacityProbeRenewalPhase, "owner_missing_or_expired")
	}
	if renewed != 1 {
		return l.failCoordination(channelCapacityRenewalPhase, "owner_missing_or_expired")
	}
	if time.Until(l.renewalDeadline()) <= 0 {
		return l.failCoordination(channelCapacityRenewalPhase, "renewal_budget_exhausted")
	}
	l.budgetMu.Lock()
	l.renewalBudget = started.Add(channelCapacityLeaseTTL - channelCapacityRenewalSafetyMargin)
	l.budgetMu.Unlock()
	l.renewalRetry.Store(false)
	return true
}
func (l *ChannelCapacityLease) maintain() {
	defer close(l.done)
	timer := time.NewTimer(channelCapacityLeaseTTL / 3)
	defer timer.Stop()
	for {
		select {
		case <-l.control.Done():
			return
		case <-timer.C:
			if !l.renew() {
				return
			}
			delay := channelCapacityLeaseTTL / 3
			if l.renewalRetry.Swap(false) {
				delay = time.Second
			}
			timer.Reset(max(0, min(delay, time.Until(l.renewalDeadline()))))
		}
	}
}
func (l *ChannelCapacityLease) publishTelemetryMarker() error {
	ctx, cancel := context.WithTimeout(context.Background(), channelCapacityMarkerTimeout)
	defer cancel()
	return channelCapacityMarkerScript.Run(ctx, l.client, []string{l.markerKey}, l.owner, channelCapacityMarkerTTL.Milliseconds()).Err()
}
func (l *ChannelCapacityLease) markTelemetryLost() {
	l.telemetryMu.Lock()
	first := !l.telemetryLost
	l.telemetryLost = true
	l.telemetryMu.Unlock()
	if first {
		channelCapacityMarkLostOwner(l.channelID)
	}
}
func (l *ChannelCapacityLease) reconcileTelemetry(_ bool) bool {
	ctx, cancel := context.WithTimeout(l.control, channelCapacityMarkerTimeout)
	defer cancel()
	if err := l.client.ZRem(ctx, l.markerKey, l.owner).Err(); err != nil {
		return false
	}
	l.telemetryMu.Lock()
	lost := l.telemetryLost
	l.telemetryLost, l.telemetryMarker = false, false
	l.telemetryMu.Unlock()
	if lost {
		channelCapacityClearLostOwner(l.channelID)
	}
	return true
}
func (l *ChannelCapacityLease) refreshUnlimited() bool {
	// A recovery probe is exclusive even without a configured numeric cap.
	// Renew that existing owner and probe atomically; telemetry-only admission
	// would keep its count alive while allowing the probe gate to expire.
	if l.waitProbeOwner != "" && !l.waitProbeAvailable.Load() {
		return l.renew()
	}
	l.telemetryMu.Lock()
	defer l.telemetryMu.Unlock()
	ctx, cancel := context.WithTimeout(l.control, channelCapacityTelemetryTimeout)
	defer cancel()
	counted, err := channelCapacityCountAdmitScript.Run(ctx, l.client, []string{l.key}, l.owner, channelCapacityLeaseTTL.Milliseconds(), l.attributedOwner).Int()
	if err == nil && counted == 1 {
		l.telemetryRegistered = true
		return l.reconcileTelemetry(l.telemetryMarker)
	}
	l.markTelemetryLost()
	if l.publishTelemetryMarker() == nil {
		l.telemetryMarker = true
	}
	return false
}
func (l *ChannelCapacityLease) maintainUnlimited() {
	defer close(l.done)
	l.telemetryMu.Lock()
	delay := channelCapacityLeaseTTL / 3
	if !l.telemetryRegistered {
		delay = 0
	}
	l.telemetryMu.Unlock()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-l.control.Done():
			return
		case <-timer.C:
			delay = channelCapacityTelemetryRetry
			if l.refreshUnlimited() {
				delay = channelCapacityLeaseTTL / 3
			}
			if l.waitProbeOwner != "" && !l.waitProbeAvailable.Load() {
				delay = max(0, min(delay, time.Until(l.renewalDeadline())))
			}
			timer.Reset(delay)
		}
	}
}
func AcquireRequestChannelCapacity(c *gin.Context, channelID int) (*ChannelCapacityLease, *types.NewAPIError) {
	settings, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	return AcquireSelectedChannelCapacity(c.Request.Context(), c, channelID, settings)
}

// markSaturatedAllocation records only the selected logical pool. Saved routes
// keep their next independent Key on the same channel eligible.
func MarkSaturatedAllocation(c *gin.Context, channelID int) bool {
	allocation, _ := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if allocation.ChannelID != channelID || allocation.EntryID <= 0 {
		return false
	}
	state := RequestPolicy(c)
	if !slices.Contains(state.CapacityRejectedKeyEntryIDs, allocation.EntryID) {
		state.CapacityRejectedKeyEntryIDs = append(state.CapacityRejectedKeyEntryIDs, allocation.EntryID)
	}
	return true
}

func RetryChannelAdmission(c *gin.Context, channelID int, err *types.NewAPIError, retry *RetryParam) bool {
	if !IsChannelCapacityError(err) {
		return false
	}
	state := RequestPolicy(c)
	decision := PolicyDecision{Action: "stop", Reason: string(err.GetErrorCode()), Source: "capacity"}
	_, pinned, _ := GetChannelConstraints(c).ResolvedPin()
	if channelID > 0 && c.Request != nil && c.Request.Context().Err() == nil && !pinned && !ShouldSkipRetryAfterChannelAffinityFailure(c) && state.SessionMode != "strict" && !c.Writer.Written() {
		poolOnly := err.GetErrorCode() == types.ErrorCodeChannelCapacitySaturated && c.GetBool("channel_capacity_fixed_key") && MarkSaturatedAllocation(c, channelID)
		if poolOnly {
			retry.restoreUnusedAutoGroupAttempt(c, channelID, state.selectedAutoGroupRetry)
			decision.Action = "select"
		} else if !slices.Contains(state.CapacityRejectedChannelIDs, channelID) {
			state.CapacityRejectedChannelIDs = append(state.CapacityRejectedChannelIDs, channelID)
			if err.GetErrorCode() == types.ErrorCodeChannelCapacitySaturated && !slices.Contains(state.SaturatedChannelIDs, channelID) {
				state.SaturatedChannelIDs = append(state.SaturatedChannelIDs, channelID)
			}
			retry.restoreUnusedAutoGroupAttempt(c, channelID, state.selectedAutoGroupRetry)
			decision.Action = "select"
		}
	}
	state.AddEvent(PolicyEvent{ChannelID: channelID, Status: err.StatusCode, ErrorCode: string(err.GetErrorCode()), ErrorSource: "local", Decision: decision, Health: "unchanged"})
	return decision.Action == "select"
}
