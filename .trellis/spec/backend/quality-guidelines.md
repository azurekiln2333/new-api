# Quality Guidelines

## Process-lifetime profiler upload fixtures

`StartPyroScope()` starts a process-lifetime collector. Ownership-order fixtures
run serially in separate child test processes, so collector goroutines do not
outlive a fixture into unrelated tests. `pyroscopeUploadRate` is copied
synchronously into `pyroscope.Config.UploadRate`; zero preserves the dependency's
15-second production default. Only the isolated child may temporarily set it to
500ms and restore the prior value with `t.Cleanup`. Workers must never read that
mutable test setting after startup.

Pinned pyroscope-go v1.2.7 starts its ticker before recording the sampling start
time. Its first-tick adjustment can defer upload close to twice the configured
interval. Do not set a test deadline at that production boundary or add artificial
CPU load to hide it. Keep a bounded wait for the real HTTP CPU profile bytes, both
ownership orders, heap/alloc snapshots and failed-start ownership release. A short
test upload cadence changes waiting cost without replacing these assertions.

## Asynchronous quota work in request fixtures

### 1. Scope / trigger

Apply when a controller test restores global database/Redis state after a request
that can asynchronously refund reserved wallet and token quota.

### 2. Signatures

`model.IncreaseUserQuota(id, quota, db)` and `DecreaseUserQuota(id, quota, db)`
schedule quota-cache work only when `common.RedisEnabled` is true. Retain their
existing inner cache guards, SQL ordering and asynchronous enabled-cache behavior.
`BillingSession.Refund` schedules wallet refund before token refund; handler
completion and its `refunded` flag are not completion signals for that work.

### 3. Contracts

The `TestChannelWaitRouting` fixture disables Redis, batching and unrelated quota
warnings. Capture its DB/LOG_DB handles. Await both exact persisted wallet and
token targets before asserting the remaining accounting invariants or restoring
fixture globals. Under these conditions the token refund SQL follows wallet SQL
and its disabled scheduling guard; no nested quota-cache worker is created.
This is a fixture-specific boundary, not a general Redis-enabled completion API.

### 4. Validation and error matrix

| Observation | Meaning |
| --- | --- |
| HTTP handler finished | Refund may only have been queued |
| Wallet restored, token still reserved | Refund is incomplete |
| Both exact SQL balances restored, Redis/batching disabled | The fixture-sensitive refund quota/cache work has finished |
| Redis enabled | SQL balances alone do not fence asynchronous cache work |
| Early assertion/request failure | Cancel and close the gateway, observe handler completion, then await accounting before LIFO cleanup restores globals |

### 5. Good / base / bad cases

Good: assert a full refund for a rejected request and exactly one charge for a
successful retry. Base: a canceled admission wait never reserves quota. Bad:
sleep, weaken expected balances, or treat global pool counts as request completion.

### 6. Tests required

Keep `TestChannelWaitRouting`'s exact `tc.wantCharge` targets, consume-log count,
one reservation across retries and capacity-release assertions. Its last-registered
cleanup may derive the charge from committed consume logs solely to handle an
early cancellation; it must not replace normal expectations. Use bounded query
contexts and observable-state polling. Verify the existing real-dialect and race
selectors in hosted CI; source review does not establish execution success.

### 7. Wrong vs correct

Wrong: `wallet == original` proves the refund and all cache tasks finished.
Correct: trace every nested task, avoid scheduling disabled cache work, and wait
for the exact wallet/token outcome under the explicit fixture conditions.

## Usage-report fixtures and activation isolation

Fixtures that execute actual settlement must initialize every enabled reporting
store before issuing requests. `testutil.MigrateUsageStatisticsForTestDatabase`
creates the event/projection and coverage/ownership tables; it does not create
`QuotaData`. When legacy export is enabled, migrate `QuotaData` in the fixture as
well. A failed legacy mirror retains occurrence-keyed retry evidence, so replacing
the global database without completing the owning report can make later lineage
activation correctly fail as not ready. Never clear pending evidence or weaken
activation to make an unrelated test pass.

Use a real empty retained-source Inspect -> Run -> Activate sequence for reader
cutover fixtures. Assert the source is actually empty and preserve exact baseline
proof. Synthetic marker seeding belongs only to the existing private model-test
helper. SQL callbacks that observe task insertion must match the Task schema;
usage-event or ownership inserts are not task insertions. Fixed-name usage tables
need explicit isolation/cleanup even when other fixture tables use a prefix.

Hosted full-package tests must cover fixture order alongside real-dialect focused
tests. A focused pass alone does not prove global database and pending-buffer
isolation.

> Code quality standards for backend development.

---

## Overview

<!--
Document your project's quality standards here.

Questions to answer:
- What patterns are forbidden?
- What linting rules do you enforce?
- What are your testing requirements?
- What code review standards apply?
-->

(To be filled by the team)

---

## Forbidden Patterns

<!-- Patterns that should never be used and why -->

(To be filled by the team)

---

## Required Patterns

<!-- Patterns that must always be used -->

(To be filled by the team)

---

## Testing Requirements

<!-- What level of testing is expected -->

(To be filled by the team)

---

## Code Review Checklist

<!-- What reviewers should check -->

(To be filled by the team)
