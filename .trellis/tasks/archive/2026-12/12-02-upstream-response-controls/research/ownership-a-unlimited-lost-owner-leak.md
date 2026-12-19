# OWNERSHIP A finding: unlimited lost-owner record leaks per request (Redis mode)

Status: root owns verification/commit. Static finding, no local run.

## Boundary (owned files)

- `service/channel_capacity.go`
- `service/channel_capacity_test.go` (existing file; extend only)

No caller, queue, controller, relay or contract change is required for this defect. Any queue fix below is reported to root, not implemented.

## Defect 1 (concrete): `telemetryLost` is set without the lock, so `releaseUnlimited` skips `removeLostChannelCapacityOwner`

`service/channel_capacity.go:507-573` (`acquireUnlimitedChannelCapacity`), two paths:

- `common.RDB == nil` path (508 lines 543-552): takes `telemetryMu`, sets `telemetryLost = true`, calls `addLostChannelCapacityOwner`. Symmetric.
- registration-failure path (line 563): `lease.telemetryLost = true` written **without** `telemetryMu`, then `addLostChannelCapacityOwner(channelID)`.

`service/channel_capacity.go:587-619` (`releaseUnlimited`) reads the flag under the lock:

```
l.telemetryMu.Lock()
lost := l.telemetryLost
l.telemetryRegistered, l.telemetryMarker, l.telemetryLost = false, false, false
...
l.telemetryMu.Unlock()
if lost { removeLostChannelCapacityOwner(l.channelID) }
```

Write at 563 is not protected by the mutex the read at 594 uses, and it happens **before** `go lease.maintainUnlimited()` (line 570) starts. Interleavings where release wins the race:

1. `AcquireChannelCapacity` (unlimited, Redis enabled, registration error) -> `telemetryLost = true` (line 563, no lock) -> `addLostChannelCapacityOwner` (567) -> `go maintainUnlimited` (570). The goroutine has not been scheduled yet; `done` is still open but `maintainUnlimited` has not taken `telemetryMu`.
2. The attempt finishes immediately (short request, early error, client disconnect) and calls `Release` -> `releaseCountingHandle` -> `releaseUnlimited` -> `l.cancel`, `<-l.done` (maintain exits without ever touching `telemetryLost`).
3. `releaseUnlimited` reads `telemetryLost`. A release that runs before the (unsynchronized) store at line 563 observes `false`; Go's memory model gives no happens-before between that store and the locked read.
4. `lost` is `false`, so `removeLostChannelCapacityOwner(channelID)` never runs for that attempt.

Result: `channelCapacityLostOwners.counts[channelID]` strictly increases by one per failed-registration unlimited attempt and is never decremented. Since `ReadChannelConcurrency` (`service/channel_capacity_metrics.go:61-66`) marks a channel `localIncomplete` while `hasLostChannelCapacityOwner` is true, the channel stays permanently "cluster unavailable" after the first such attempt, forever, on that process, even at 1 RPM.

Interleaving 3 is the deterministic consequence of an unsynchronized store racing a locked read; it does not need a large RPM, only one unlimited request whose registration reply is lost/errors followed by a fast `Release`.

Secondary contributor on the same path: line 563 is also read by `refreshUnlimited` (`markTelemetryLost` line 690-701 uses a locked read-modify-write). The unlocked store at 563 can make the locked RMW there observe `telemetryLost == true` and skip the `add`, while this path already added -> paired correctly in that order only; the lost-flag store is the single defect.

## Defect 2 (concrete, same file/scope): the same record is never armed on the other RDB-missing/retry transition

`refreshUnlimited` (`service/channel_capacity.go:648-687`) calls `l.markTelemetryLost()` **after** it already holds `l.telemetryMu` at line 656-660? No: it releases the lock at 660 and then calls `markTelemetryLost`, which is safe. Verified: no re-entrant lock there.

`acquireRedisChannelCapacity` (`service/channel_capacity.go:725-751`) leaves `telemetryLost` unarmed for limited leases by design (they fail closed); no change needed.

## Non-findings (checked, no change)

- `Release` of a limited lease: `once`-guarded, waits for `maintain`, then `ZRem key owner`; a stale release cannot remove a successor's owner (`service/channel_capacity.go:420-451`). Duplicate release is idempotent.
- Canceled stream lifecycle: `newChannelCapacityLease` binds request cancellation to the lease context but renewal uses `control`, so a canceled client does not stop renewal while the upstream drains; `WithChannelCapacityCancellation` reattaches only cancellation loss (`service/channel_capacity.go:338-373`).
- Queue grant cancellation race: `ChannelWaiter.Wait` drains a raced grant and releases it (`service/channel_wait.go:183-206`); `controller/relay.go:635-667` releases a grant it re-validates away.
- Dashboard read is non-mutating (`service/channel_capacity_metrics.go:77-118`); it never reaps, so nothing can reset the leaked counter from the console either.

## Fix (2 lines)

- Set `telemetryLost` under `telemetryMu` in the registration-failure path, matching the `RDB == nil` path.
- Keep the existing unconditioned owner-entry removal in `releaseUnlimited`; it is what makes a lost reply safe.

## Regression coverage (deterministic, existing file)

`TestChannelCapacityUnlimitedRegistrationLeakRegressions` in `service/channel_capacity_test.go`:

- local (memory mode): unlimited attempt release leaves `counts` empty and the instance sample back to 0, repeated acquire/release loop.
- Redis mode with an unreachable client (closed pool): unlimited attempt acquires (never rejects), `hasLostChannelCapacityOwner` true while live, `Release` clears it, sample becomes available again after a healthy client is installed; repeat 3 times to prove no accumulation.
- registration-failure + immediate release ordering: cancel the maintenance loop deterministically (`close(l.done)` fixture like
  `transient and ambiguous renewal preserve confirmed ownership only`) or, simpler, use a client whose `Eval` fails, release at once and assert `counts` empty and `channelCapacityLostOwners.counts` has no entry.
- limited-lease control: duplicate release + canceled client still clears only its own owner (already covered in `TestChannelCapacityLocalLifecycle`/`TestChannelCapacityRedis`; only assert the new counter is untouched).

No production cap is disabled, no foreign owner removed, no counter reset, no local fallback introduced, no deadline inflated.
