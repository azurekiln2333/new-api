# Lease detail: gap analysis and minimal contract

Status: read-only design check, 2026-12-05. **No source was modified and nothing
was committed.** Everything below is derived from the current checkout; nothing
is evidence that a runtime or hosted gate passed.

Sources read in full: `design.md`, `implement.md`, `prd.md` of this task,
`service/channel_capacity.go`, `service/channel_capacity_metrics.go`,
`service/channel_diagnostic_capacity.go`, `controller/channel_concurrency.go`,
`service/request_policy.go`, `router/channel-router.go`.

## 0. Scope statement and the missing brief text

The request cites "brief 第 2.5". **No such section exists in this task.**
`12-03-key-capacity-accounting/prd.md` has no numbered sections, and a full-text
search for `brief`, `2.5`, `租约明细`, `lease detail` and `request ID` across
`prd.md` / `design.md` / `implement.md` returns zero matches. The nearest
authoritative text is `design.md` §4 "Capacity identity, leases and waiting" and
`design.md` §6 "Metrics and frontend composition".

`design.md` §6 explicitly requires extending
`GET /api/channel/concurrency` with **counts only** — pool kind, current,
effective limit, scope, sample time. Neither design.md nor prd.md requires
per-lease metadata (request ID, protocol kind, node, start time, duration) or a
persisted per-request channel/Key attempt trail.

So this report treats the requested items as **unconfirmed requirements**. The
contract below is a proposal that satisfies them without contradicting the
confirmed design. Per the task rule "If implementation proves a confirmed rule
cannot be met without changing user-visible semantics, report the specific
evidence to root", the per-lease/trail scope itself needs root's confirmation
before it becomes implementation work.

## 1. What exists today

### Live capacity state (the only lease data that exists)

| Item | Location | Content |
| --- | --- | --- |
| Shared owner set | Redis ZSET `new-api:channel-capacity:<channelID>` | member = `uuid.NewString()` owner token, score = expiry epoch-ms |
| Incomplete marker | Redis ZSET `new-api:channel-capacity-incomplete:<channelID>` | same shape, telemetry-loss signal |
| Instance counts | `localChannelCapacity.active map[int]int` | channel ID → live count |
| Lost-owner counts | `channelCapacityLostOwners.counts map[int]int` | channel ID → count |
| Read-only sampler | `ReadChannelConcurrency` (`channel_capacity_metrics.go:44`) | count + scope + sample time |
| Public API | `GetChannelConcurrency` (`controller/channel_concurrency.go:34`) | `id, current, limit, scope, sample_time` |

Owner tokens are generated at `service/channel_capacity.go:529` (unlimited) and
`:727` (Redis-limited) and are never registered anywhere durable. **There is no
map from owner token to request identity.**

### Attempt / skip trail

`service/request_policy.go` already records, per request:
`PolicyEvent{Attempt, ChannelID, Group, Rule, Status, ErrorCode, ErrorSource,
ElapsedMS, Decision{Action,Reason,Source}}` via `AddEvent`, plus the exclusion
sets `FailedChannelIDs`, `SaturatedChannelIDs`, `CapacityRejectedChannelIDs`,
`UpstreamBusyChannelIDs`, `BudgetRejectedChannelIDs` and
`ChannelSelectionExclusions()`.

This is exactly the "channels/Keys tried and why skipped" data. It is
**per-request, in memory only**, and today is persisted only into an error log's
`admin_info.request_policy` on failure (`service/relay_error.go`). There is no
per-attempt record for successful requests, and no Key identity in the event
(`ChannelID` only — no allocation ID).

### Node identity

`common.NodeName` (`common`, `var NodeName = ""`) is the existing node label used
by log `node_name`/`submit_node_name`. A lease record must use this, not a new
identifier.

## 2. Gap list

G1. **No per-lease metadata.** The ZSET stores only an opaque token and an
expiry. Request ID, protocol kind, node, start time and duration cannot be
recovered from it, and the token is generated inside `Acquire*` where no request
identity is passed in.

G2. **`ChannelCapacityLease` carries no identity.** The struct
(`channel_capacity.go:294-333`) has `channelID`, `owner`, `key`, `cancel`,
`once`, and telemetry fields. No request ID, protocol, node or start time.

G3. **`Acquire` signature has no identity parameter.**
`AcquireChannelCapacity(ctx, channelID, settings)` and
`AcquireRequestChannelCapacity(c, channelID)` cannot record a protocol kind or
request ID without a caller-supplied value; the gin context is available only in
the second form.

G4. **No Key dimension anywhere in capacity.** `channelCapacityKey(channelID)`
keys pools by channel only; `localChannelCapacity` is `map[int]int`. The Key
independent pool (`design.md` §4) is **not implemented** — this task is
`planning` and no Key-pool code exists in the checkout. "Current leases of a
given Key" therefore has **no data source at all**, before or after this design.

G5. **No skip trail persistence.** `PolicyEvent` is memory-only and is written
out only on an error log. There is no successful-request trail and no allocation
identity in an event.

G6. **Node is not recorded on the lease.** `common.NodeName` exists but is not
touched by the capacity path.

G7. **Duration is derivable, not stored.** Only the expiry timestamp is in the
ZSET. Start time is not, so `duration` cannot be computed for a live lease — only
`expires_in` could be.

## 3. Minimal data contract (proposal)

### 3.1 Lease descriptor (admin read model, never credential-bearing)

```
LeaseDescriptor {
  channel_id      int     // required
  allocation_id   int64   // 0 when the pool is channel-shared (today: always 0)
  pool_kind       string  // "shared" | "key"
  owner_token     string  // the existing uuid owner; opaque, already non-secret
  request_id      string  // gateway request ID (common.RequestIdKey)
  protocol        string  // "http" | "sse" | "ws" | "task" | "test"
  node            string  // common.NodeName at admission
  started_at      int64   // unix ms, set at admission
  lease_expiry    int64   // unix ms, the existing ZSET score
  scope           string  // "cluster" | "instance"
}
```

Rules:
- All timestamps unix milliseconds, matching `SampleTime`/`leaseExpiry` usage.
- `protocol` is set by the caller that knows the transport; never inferred.
- No credential, upstream URL, header, model name, user ID or quota in the
  descriptor. `design.md` §6 requires metrics to be credential-free, read-only
  and batched; the same rule applies here.
- Nothing in the descriptor may be derived from a value that is unavailable —
  absent data is omitted or `null`, never fabricated (same discipline as the
  existing `Current *int` nil-means-unavailable contract).

### 3.2 Where it is stored

Two options; the choice is a technical-review item for C plus root.

**Option A — extend the existing ZSET member.** Not viable. The member is the
owner token and is used verbatim by `channelCapacityAcquireScript`,
`channelCapacityRenewScript` and `ZRem` on release; changing its format changes
the atomic admission contract that design.md §4 freezes.

**Option B — a parallel Redis HASH per channel.** `new-api:channel-capacity-detail:<channelID>`,
field = owner token, value = a bounded JSON descriptor, `PEXPIRE`ed on the same
TTL as the owner entry. Written inside the same admission script (or a second
bounded command at admission — not atomic with admission, so the read model must
tolerate a detail entry without a matching live owner and vice versa).

Option B keeps the frozen ZSET script semantics intact and is the only option
compatible with design.md §4's "Retain the existing expiring owner-token lease,
Redis server time, owner-specific renew/release". Its documented weakness is that
it is best-effort detail, consistent with the already documented best-effort
cluster count.

Instance mode writes the same descriptor into a bounded in-process map instead of
Redis — mirroring the existing `localChannelCapacity` / `ReadChannelConcurrency`
split, and carrying the same honest `scope: "instance"` label.

Because G4 leaves no Key pool today, `pool_kind` is always `"shared"` and
`allocation_id` is always `0` until C implements the Key pool. The descriptor
schema includes both fields now so the Key pool does not require a second
contract change.

### 3.3 Skip trail contract

Reuse `PolicyEvent` rather than a new type, and add two fields:

```
PolicyEvent += {
  AllocationID int64  // 0 until the Key pool exists
  Skipped      bool   // true when the event records an exclusion, not an attempt
}
```

The trail is per request and derived from `RequestPolicy(c).Events()`. It is
**not** a new durable store. If a persisted trail is required, that is a new
requirement not present in design.md (`design.md` §5 only allows "admin-only
snapshot/cost fields to existing diagnostics"), and it must be confirmed first.

## 4. Acquire / Release write points

| # | File:line (current) | Change | Owner |
| --- | --- | --- | --- |
| 1 | `service/channel_capacity.go:727` `acquireRedisChannelCapacity` | owner token is created here; needs the descriptor passed in and written with the admission | C |
| 2 | `service/channel_capacity.go:529` `acquireUnlimitedChannelCapacity` | same for the unlimited path (best-effort only, may never reject) | C |
| 3 | `service/channel_capacity.go:469` `AcquireChannelCapacity` | signature must accept an optional descriptor; callers without one keep today's behaviour | C |
| 4 | `service/channel_capacity.go:866` `AcquireRequestChannelCapacity` | can derive `request_id` from the gin context; `protocol` still needs an explicit argument | C |
| 5 | `service/channel_capacity.go:420` `Release` (limited) | `ZRem` from the detail hash in the same place the owner `ZRem` happens | C |
| 6 | `service/channel_capacity.go:587` `releaseUnlimited` | pipeline the detail `ZRem` alongside owner and marker | C |
| 7 | `service/channel_capacity.go:791-841` `renew` / `maintain*` | must refresh the detail TTL exactly when the owner TTL is refreshed, or live detailed leases silently expire | C |
| 8 | `service/channel_capacity.go:294-333` `ChannelCapacityLease` | add `requestID`, `protocol`, `node`, `startedAt` fields | C |
| 9 | `service/channel_diagnostic_capacity.go:29` `Acquire` | pass `protocol: "test"` (or the management kind) for console operations | C |

`protocol` values are set by the transport caller, not by the capacity layer:
HTTP/SSE in `controller/relay.go:511,1076`, WS in
`relay/responses_websocket.go:414`, tasks in `relay/relay_task.go` (F-owned),
tests in `controller/channel-test.go:332` (D-owned).

## 5. Key independent-pool integration points

The Key pool does not exist. When C implements it (`design.md` §4, `implement.md` C),
these are the seams a lease detail must follow:

K1. **Pool key.** `channelCapacityKey(channelID)` → a pool-keyed function, e.g.
`channelCapacityPoolKey(channelID, allocationID)` where `allocationID == 0` is the
shared pool. Detail keys must mirror the same partitioning or per-Key detail is
unattributable.

K2. **Identity.** `design.md` D4: the stable `allocation_id` is the capacity
identity — never credential text or array position. So the detail descriptor's
`allocation_id` comes from the selected allocation, surfaced today as
`model.ChannelAllocation` via `common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)`.

K3. **Selection → admission.** `controller/relay.go` `getChannelWithCapacity`
selects, then `AcquireRequestChannelCapacity` admits. The descriptor must be
built **after** selection so it carries the allocation, but passed **at**
admission so it is recorded once.

K4. **Transitions.** `design.md` §4 requires that a policy change never resets
counters and that old owners drain. The detail hash must survive
shared↔independent transitions with the same rule: a stale descriptor is expired
by TTL, never migrated into a fresh pool.

K5. **Queue grants.** `design.md` §4: "Queue grants already own their slot and
are not reacquired." A granted lease's descriptor is written when the grant is
taken, not when it is dispatched, or the trail would double-count.

## 6. Query API: required files

| File | Status | Content |
| --- | --- | --- |
| `service/channel_capacity_metrics.go` | exists, C-owned | add a bounded `ReadChannelLeases(ctx, channelIDs, keys) []LeaseDescriptor`; read-only, batched, never mutating |
| `controller/channel_concurrency.go` | exists, C-owned | add `GetChannelLeaseDetail`; reuse the existing `maxChannelConcurrencyIds = 200` bound and the same `ids=` parsing |
| `router/channel-router.go` | exists, **not** in A–H ownership list | one route line; `implement.md` C says "New common response error codes or router changes require root-assigned additional files" |
| `controller/channel_concurrency_test.go` | exists, H-owned | regression for the new handler and its bounds |

New files are **not** required. The natural home is the existing
`GET /api/channel/concurrency` contract with a `detail=1` extension, or a sibling
`GET /api/channel/leases`. Either way it needs a router line, which is not
currently owned by any A–H slot — that is a root assignment, not mine to take.

## 7. Conflict list against current `service/channel_capacity.go` work

Observed in the worktree at the time of this review (HEAD `5ce0fd506`):

C1. **`service/channel_capacity.go` is staged with a 92-line deletion**
(`git diff --cached`, 7 insertions / 92 deletions). The staged content removes
`scheduleReleaseCleanup`, `releaseRetryStarted`, `releaseCleanupDone`,
`channelCapacityReleasePhase` and `channelCapacityReleaseRetryInterval`, and
reverts release to a fire-and-forget `ZRem`.

C2. **That staged change reverts HEAD behaviour.** HEAD already contains
`62ff9d69c fix(capacity): retry failed lease cleanup` and
`0561af97b fix(capacity): extend failed cleanup horizon`, which introduced
exactly the code the staged diff deletes. The staged state is therefore behind
HEAD for this file. This is a pre-existing peer state, recorded here as evidence;
I did not modify, stage, revert or comment on it in Git.

C3. **Every write point in §4 is inside that churning file.** Rows 1-8 are
conflicting today: any lease-detail edit to `channel_capacity.go` collides with
whichever side of C1/C2 is authoritative. **Do not start C's lease-detail work
until the `channel_capacity.go` state is settled by root.**

C4. **`service/channel_capacity_test.go` is staged with 262 changed lines**, so
the regression surface for lease lifecycle is also in flux.

C5. **Frontend concurrency consumers are staged as well**
(`use-channel-concurrency.ts`, `channel-concurrency-context.tsx`,
`channel-concurrency-summary.tsx` and the hook test). A `detail` extension to the
same endpoint must not disturb the existing `{items:[{id,current,limit,scope,sample_time}]}`
shape, because these consumers already depend on it.

C6. **`controller/request_policy.go`, `model/request_policy.go` and its test are
staged.** Any change to `PolicyEvent` (§3.3) collides with that staged work.
Extending `PolicyEvent` was **not** requested and is not required by design.md;
treat it as optional and blocked until that file is settled.

C7. **This task is `planning`.** `implement.md` releases ownership only after
root reviews `design.md`. Nothing in §3-§6 is authorized to be implemented yet.

## 8. Open questions for root

Q1. Is per-lease metadata (request ID / protocol / node / start / duration) and a
persisted attempt trail actually in scope? It is **not** in `prd.md`, `design.md`
or `implement.md`, and `design.md` §6 only asks for counts. If it is in scope,
the source brief section must be supplied — "brief 2.5" does not exist in this
task.

Q2. Which side of the `channel_capacity.go` divergence (C1 vs C2) is
authoritative? Lease detail cannot be written against a moving release path.

Q3. Who owns the `router/channel-router.go` route line? No A–H slot does today.

Q4. Should the trail be memory-only (`PolicyEvent`), or durable? Durable is a new
requirement beyond design.md §5.

Q5. Until the Key independent pool lands (G4), `pool_kind` is always `shared`
and `allocation_id` always `0`. Accept a descriptor that always reports those
values, or defer the whole lease-detail item until C's pool exists?

## 9. What this report does not claim

- No source file was modified; no Git command changed the index or worktree.
- No build, test, lint, typecheck, format or database probe was run.
- Nothing here asserts that any lease-detail feature exists or works.
- The `channel_capacity.go` staged state (C1/C2) is reported as observed peer
  state, not as a defect I fixed or introduced.
