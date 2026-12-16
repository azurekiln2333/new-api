# Channel coordination and publication

## 1. Scope / trigger

Apply when changing Redis channel admission, queue retries, or cross-node channel
cache publication. A lost response may follow a committed Redis mutation.

## 2. Signatures

- `model.ReloadChannelCache(ctx context.Context) error` publishes a complete
  routing snapshot or the bound-user index on nodes without routing cache.
- The channel sync callback returns that error before a master scans plugins.
- Admission and queue operations use the existing bounded admission timeout.

## 3. Contracts

Registration replay with the same ticket preserves its original deadline and
FIFO position. Grant replay uses a short-lived owner-bound receipt, returning a
grant only while its original slot and optional probe remain owned and live.
Replay never renews a lease or resurrects an expired grant. Cancellation and
ambiguous-result cleanup remove only that attempt's owner and receipt.

A failed database load, allocation projection, ability load, or stale generation
leaves the published snapshot intact and returns an error. Sync does not advance
its applied revision until publication succeeds; recovery retries the same
revision. Cache-disabled followers still refresh user bindings. Only masters
scan scheduled plugins after successful publication.

## 4. Validation and error matrix

| Condition | Required behavior |
| --- | --- |
| Redis executes a mutation but reply is lost | Same-owner replay stays idempotent |
| Receipt's slot or probe has expired | Do not reconstruct or extend the grant |
| Registration repeats | Preserve queue order and original deadline |
| Channel load fails or is superseded | Keep old snapshot and unapplied revision |
| Failure recovers without another topic bump | Publish, then acknowledge pending revision |

## 5. Good / base / bad cases

Good: a socket EOF after a granted Lua script replays the same live reservation.
Base: an ordinary request acquires and releases its own slot.
Bad: replaying registration extends a deadline, or a failed cache reload reports
success and permanently skips the pending channel update.

## 6. Tests required

Use real Redis for `TestChannelCapacityRedis`,
`TestChannelCapacityCoordinationDiagnostics` and `TestChannelWaitRedis`, including
the socket EOF fixture and owner-specific cleanup. Run the existing admission and
waiting race selector. Run
`TestNodeSyncChannelReloadFailureKeepsRevisionUntilPublication` with
`TEST_TASK_DB_DIALECT=sqlite|mysql|postgres`; each top-level test must pass without
skips. Retain existing three-database cache/bound-index stale snapshot tests.

## 7. Wrong vs correct

Wrong: disabling Redis errors or claiming a cache attempt proves synchronization.
Correct: keep admission fail-closed, classify safe diagnostic stages, preserve
owner identity across retries, and acknowledge only completed publication.

## Capacity participant visibility and admission authority

### 1. Scope / trigger

Apply when changing channel capacity admission, participant registration or
policy/target resolution. Superseded by PR #176; see
[p0-incident-guardrails.md](./p0-incident-guardrails.md) for the full outage
record and forbidden patterns.

### 2. Signatures

`EnsureChannelCapacityParticipant(ctx, channelID, bootID, database) error` in
`model/channel_capacity_policy.go` inserts the participant row with
`clause.OnConflict{DoNothing: true}` and never reads or locks the `channels`
row. `beginChannelPoolPolicy(ctx, channelID)` in
`service/channel_capacity_policy.go` schedules it once per boot per `channelID`
outside the process mutex and never checks the result. The first request for each
cold channelID still waits synchronously for the INSERT to return (independent
admission timeout, default 3000 ms, may cover connection-pool wait); first access
to two channels performs two inserts.
`channelPoolPolicy.resolveTarget(ctx, allocation, matchEntryOnly)` resolves a
fresh read-only snapshot per request; `matchEntryOnly=true` is only for queued
waiters (`service/channel_key_wait.go`), direct admission passes `false`.

### 3. Contracts

The live Redis TTL ZSET (`channelCapacityLeaseTTL = 30s`, `channelPoolAcquireScript`
and friends in `service/channel_key_capacity.go`) is the sole multi-node
runtime concurrency authority: a dead or partitioned boot's entries expire on
their own. Durable participant rows are visibility metadata only, never drain
proof; `channelPoolPolicy.drain` is a no-op and `FlushChannelCapacityDrains`
polls nothing. Per-request admission performs no database transaction and no
`lockForUpdate` on `channels` / `options` / `users`, and never waits on durable
participant, generation or pending-fingerprint state (this refers to other
nodes' persisted drain state; the local synchronous registration INSERT that
the first request per channel per boot waits for, bounded by the admission
timeout, is described above and in `p0-incident-guardrails.md`).
Lua scripts must pass `KEYS[]` in the exact positions they read and must not
return a false error
for unlimited channels or a Key pool switch.
`UpdateChannelCapacityParticipant` and `RetireChannelCapacityParticipantTx` are
explicit administrative/fixture tooling only, never on the admission path.

**Known baseline gap (keep the prohibition; do not claim compliance yet):**
`service/channel_key_capacity.go:155` and `service/channel_key_wait.go:111,180`
resolve targets through `service/channel_capacity_policy.go:150`; the baseline
`model/channel_key_entry.go:773,776` still opens a transaction and calls
`lockForUpdate` on the channel row (`model/locking.go:20-24,34-35` skips it
only on SQLite). On MySQL/PostgreSQL another transaction holding that channel row
blocks admission before Redis is acquired. The SQLite-only, Redis-disabled
pre-warmed fixture at `service/channel_capacity_test.go:2501,2508-2509,2544-2552`
cannot prove the two networked databases. Record this call-site and two-database
evidence gap until code removes the lock.

### 4. Validation and error matrix

| Event | Required behavior |
| --- | --- |
| Another transaction holds the `channels` row lock | Admission still proceeds on the fresh snapshot and Redis ZSET |
| A peer boot died or is partitioned | Its Redis owners expire within the lease; nothing blocks |
| Stale pending policy or generation | Advisory only; next request resolves the current snapshot |
| Queued diagnostic credential/revision changes | `matchEntryOnly=true` refreshes the entry, grants once capacity frees, then rejects the stale credential |
| Direct admission with stale revision/key | Reject as stale before acquiring |
| Redis lease expired | `ZREMRANGEBYSCORE` self-heals on the next acquire; never resurrect an expired owner |

### 5. Good / base / bad cases

Good: admission runs a single Redis Lua acquire and resolves a read-only
snapshot; a dead boot's ZSET entries expire and the pool self-heals. Base: a
live boot registers each `channelID`'s participant row once per boot with an
idempotent insert. Bad:
`SELECT ... FROM channels FOR UPDATE` inside a per-request transaction, a
TTL-less SQL `boot_id` drain barrier, or a background poller over all channels
(the pre-#176 P0 regression).

### 6. Tests required

Run `service/channel_capacity_test.go`
(`TestChannelCapacityAdmissionIgnoresChannelRowLock`,
`TestChannelCapacityStalePendingAndDeadBootsDoNotBlock`,
`TestChannelCapacityRedisStaleLeaseSelfHeals`,
`TestChannelPoolRedisScriptsRenewQueueAndUnlimitedSwitch`),
`controller/channel_test_request_test.go`
`TestChannelDiagnosticReadmissionUsesCurrentCapAndPolicy`, and the existing
capacity/drain race selectors with real Redis. Preserve the exact
stale-revision result, zero upstream dispatch and zero final live leases.

### 7. Wrong vs correct

Wrong: serialize admission on the channel row lock and keep a durable drain
proof. Correct: lock-free participant visibility, Redis TTL ZSET authority,
and a fresh read-only snapshot per request.

## Upstream HTTP 429 channel cooldown avoidance

See also [p0-incident-guardrails.md](./p0-incident-guardrails.md): wait-queue
tickets use the short `channelWaitTicketLeaseTTL = 10s` lease, and
`ShutdownChannelWaiters` removes this node's tickets before `srv.Shutdown`.

### 1. Scope / Trigger

R33 is opt-in cross-request channel avoidance, independent of channel capacity,
health and request-local failed-channel exclusions.

### 2. Signatures

`ChannelSettings` stores `avoid_after_429_enabled` (default false), optional
`*int` threshold (1 or 2, default 1) and cooldown seconds (1..86400, default 60).
`relaykit/dto/channel_429_avoid.json` is the shared backend/editor limits source.
`service.RecordChannel429Avoid` records once per `BeginAttempt`;
`ClearChannel429Avoid` is best-effort after a committed setting-off publication.
`model.ChannelSelectionPolicy` narrows eligible candidates before their effective
priority/weight choice. It must not perform I/O under `channelSyncLock`.

### 3. Contracts

Only received HTTP status 429 plus existing upstream-source classification counts.
Mapped 503-to-429, HTTP-200 SSE errors, WebSocket payload status, local capacity,
transport, cancelled and committed-output errors never establish that evidence.
The HTTP caller records before recognized-concurrency early continuation; task
submission captures the status only at the actual non-2xx HTTP boundary.

Shared reachable Redis is the multi-node authority. Atomic scripts use server
TIME, an observation nonce, finite TTLs and a bounded cooling index. Threshold
two uses the previous observation in the rolling cooldown window. Active probes
never extend cooldown; success never clears a newer observation. Redis-enabled
failure is fail-open without local enforcement. With Redis disabled a bounded,
expiring mutex/map is process-local only. Operations have a 200ms context deadline;
fixed stage-only diagnostics are rate-limited and contain no provider/Redis prose.

Take one snapshot per selection entry. Apply cooldown after normal exact/model
fallback, protocol, group, Key and hard request exclusions, before effective model
priority. Saved ordinary Key routes and preferred affinity yield to healthy
candidates; pins, user-bound Keys and strict affinity retain their channel with
fixed override evidence. Temporary preferred bypass never clears affinity or
increments its failure counter. Exhaust permitted auto groups' healthy candidates
before probing the earliest eligible expiry; ties retain existing priority/weight.
A probe is immediate, never a cooldown-duration capacity wait or extra retry.
Restore auto-group retry state before a second fallback pass. Setting off ignores
stale runtime state immediately and successfully clearing it makes re-enable clean.

Only fixed numeric/enum `channel_429_avoid` metadata travels inside bounded policy
events under `other.admin_info.request_policy`. Deferred error snapshots preserve
it; self/token projections remove it with admin_info. Reuse the existing admin
policy detail renderer and shared form controls, with all seven translations.

### 4. Validation & Error Matrix

| Condition | Result |
| --- | --- |
| Missing/false switch | Existing routing and setting defaults |
| Explicit zero, fractional or unsupported numeric policy | Save rejected before mutation |
| Real upstream 429 reaches threshold | Skip the channel across requests/nodes |
| Redis unavailable or local store full | Original routing; fixed rate-limited diagnostic |
| All normal candidates cooling | Earliest eligible probe, not unrelated no-channel masking |
| Candidate has local capacity/budget/Key exclusion | Never revived by cooldown probe |
| Fixed/strict candidate cooling | Keep the existing constraint and retry semantics |

### 5. Good / Base / Bad Cases

Good: A returns upstream 429, next request chooses lower-priority healthy B; real
call counters and exact wallet/token/log assertions prove the routing boundary.
Base: switch-off channels keep their prior selection behavior. Bad: a gateway's
own capacity 429 cools A, or an HTTP-200 error body is treated as received 429.

### 6. Tests Required

Existing `TestChannel429Avoid*` in the service auto-group and controller pin/retry
suites cover shared miniredis clients, rolling/active/expired windows, once-per-
attempt, source/status exclusion, eligibility, priority, saved Keys, affinity,
pins, auto groups, actual HTTP calls, accounting and admin/self projection.
Settings/save tests cover defaults, validation, raw omission and disable/clear.
Run independent relaykit build/DTO tests; real SQLite/MySQL/PostgreSQL save and
HTTP matrix, latest-release repeated startup, Linux race and real Redis remain
required hosted gates. `.github/workflows/ci.yml` must add
`TestChannel429AvoidHTTPRoutingAcrossRequests` to the existing three-database
HTTP selector with both `TEST_RESPONSES_SQL_DSN` and
`TEST_RESPONSES_LOG_SQL_DSN`, retain the three-database `TestChannelUpdate`
selector (which includes `TestChannelUpdate429AvoidSettingsAndDisabledStatePublication`),
and include `Channel429Avoid|ChannelUpdate429Avoid` in the existing admission race
selector with `CGO_ENABLED=1`. Extend the existing real-Redis selector additively
with `TestChannel429Avoid` over `./service ./controller`; preserve its capacity,
diagnostics and waiting selectors and the shared fixtures.

Selector membership is not real-Redis evidence. The current R33 service Redis
cases construct miniredis clients directly, and the HTTP fixture explicitly
disables Redis; neither consumes `TEST_REDIS_ADDR`. Their execution in the job
with the `redis:7.4` service proves only those existing test paths. Real R33 Redis
acceptance remains open until a hosted regression actually connects to
`TEST_REDIS_ADDR`, verifies received-429 threshold/cooldown and cross-client
selection against that server, and records its version with named passing cases.
Do not relabel miniredis or the local HTTP path as that proof.

`TestChannel429AvoidRealRedisSharesCooldownAcrossClients` adds the separate
real-server path in the existing service auto-group suite. It reads
`TEST_REDIS_ADDR`, verifies PING/INFO and distinct Redis CLIENT IDs, and alternates
the two independent clients through production error recording and candidate
selection for thresholds 1/2 with cache off/on. It checks shared record/skip
metadata and unchanged active cooldown expiry; cleanup removes only its own
channel state and index member. The original miniredis cases above remain intact.
The Redis workflow step explicitly supplies and requires `TEST_REDIS_ADDR`; its
existing `TestChannel429Avoid` selector includes this named test. Authored source
is not server execution: keep the real-Redis gate open until hosted named PASS
results and the actual server version are recorded.

Windows `responses.db` TempDir file-in-use cleanup does not establish a product
assertion failure or authorize editing the frozen helper.
The existing channel-configuration suite plus the dedicated Playwright spec
verify keyboard controls, bounds, saved reload, cancel/failure, mobile and themes.

### 7. Wrong vs Correct

Wrong: inspect mapped `StatusCode == 429`, mutate health/capacity or query Redis
inside model selection. Correct: require the received-status carrier and source,
record at the attempt boundary, snapshot outside the model lock and narrow only
already eligible candidates without changing retry/accounting policy.
