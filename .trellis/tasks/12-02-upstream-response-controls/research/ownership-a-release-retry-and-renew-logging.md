# OWNERSHIP A: findings 3 and 4 (assessed from source; no local run)

Status: source gaps in `service/channel_capacity.go`. Root owns verification/commit. No cap reset, no foreign-owner removal, no cause claimed for the 25/25 report.

---

## Finding 3 (confirmed): a single failed `Release` leaves this owner's lease ghosted for its full TTL, with no retry

`service/channel_capacity.go:420-451`, limited-lease branch:

```
l.once.Do(func() {
    defer l.releaseWaitProbe()
    l.cancel(context.Canceled)
    if l.client != nil {
        <-l.done
        ctx, cancel := context.WithTimeout(context.Background(), channelCapacityRedisTimeout)
        defer cancel()
        _ = l.client.ZRem(ctx, l.key, l.owner).Err()          // line 440
        _ = l.client.Publish(ctx, channelWaitNotifications, "release").Err()
        return
    }
    ...local decrement...
})
```

Concrete behavior:

- The `ZRem` error is discarded. `once` has already fired, so `Release` never tries again: `ZRem` cannot run twice, and nothing else removes `l.owner` (the count script is explicitly non-mutating, `service/channel_capacity_metrics.go:34-37,77-118`).
- The entry is only removed by a later acquire's `ZREMRANGEBYSCORE KEYS[1] -inf now` (`channel_capacity.go:196`, inside `channelCapacityAcquireScript`), i.e. the slot stays counted until `now + channelCapacityLeaseTTL` = 30s (`channel_capacity.go:32`).
- Interleaving: request A releases while Redis is momentarily unreachable/pool-exhausted (one `ZRem` exceeds `channelCapacityRedisTimeout`, 2s). A's score remains. `Acquire` of request B within 30s sees `ZCARD >= limit` and returns `ErrorCodeChannelCapacitySaturated` (`channel_capacity.go:202-203`). With `limit == 1` that is an immediate false 429 for up to 30s; a departing 1/s stream produces a steady-state ghost equal to the release-failure rate.
- Not a fail-open: the cap is never exceeded, and no other owner is touched. It is a fail-**conservative** leak bounded by TTL, and it cannot stack beyond `limit * TTL` per channel.
- The same error class also precedes an unrelated consequence: a failed `Publish` wakes no peer, but peers' `channelWaitRecoveryInterval` ticker (`channel_wait.go:26`) still sweeps, so the missing publish only delays a grant by <=1s and needs no retry.

### Concrete minimal fix (owner-specific, preserves cap and `once`)

Retry only inside `Release`, only this lease's key/member, with fixed bounded attempts and a bounded total budget, and stop early on success. It cannot exceed the cap (it only deletes) and it cannot touch a successor (member is this lease's UUID, and a late delete of an expired member is a no-op). No deadline inflation: the total wait is bounded by `channelCapacityReleaseTimeout`.

---

## Finding 4 (confirmed, narrower than "renew blocks logging")

`renew` (`channel_capacity.go:791-839`) itself is correctly ordered:

- the Redis command runs under `context.WithTimeout(l.control, commandTimeout)`; `commandTimeout` is 0 when the confirmed deadline is inside `channelCapacityRenewalSafetyMargin` (1s), and the lease fails closed in that case (791-800);
- `failCoordination` (768-776) calls `l.cancel(...)` **before** `logChannelCapacityRedisError`, and builds its diagnostic context from `channelCapacityDiagnosticContext(l.control)` (background + request id), so the log path does not inherit cancellation. The comment at 766-767 states exactly that intent and the code matches it.

Two real caveats in the same path, both in-file:

1. `retryRenewal` (`channel_capacity.go:775-789`) logs **before** deciding whether logging is safe, using `l.control`:
   ```
   logChannelCapacityRedisError(l.control, l.channelID, phase, errorClass)
   ```
   That is fine when the control context is alive, but `logChannelCapacityRedisError` early-returns on `ctx.Err() != nil` (117-119), while `logger.LogWarn` reaches `logHelper`, which takes `common.LogWriterMu.RLock()` and writes synchronously to `gin.DefaultErrorWriter` (`logger/logger.go:118-134`). `SetupLogger` holds `common.LogWriterMu.Lock()` while swapping writers (`logger/logger.go:42-77`). So a renewal warning can block the maintenance goroutine on a shared writer lock, delaying the **next** renewal tick - not the fail-closed cancellation, which already happened. It cannot extend ownership: `leaseExpiry` and the command timeout are what bound ownership, and `maintain` re-arms only inside `channelCapacityRenewalTimeout`.
   Minimal fix: hand the logger the already-sanitized background diagnostic context (`channelCapacityDiagnosticContext(l.control)`), so the warning never depends on the lease's own cancellation state. No behavioral change to admission or deadlines.
2. `retryRenewal` computes `channelCapacityRenewalTimeout(l.renewalDeadline(), ...)` twice around the log call (780-786). Cheap, but the first evaluation already decides the branch; second read can only be smaller, and the `<= 0` fallback to `failCoordination(..., "ownership_deadline")` is still fail-closed. Leave as-is.
