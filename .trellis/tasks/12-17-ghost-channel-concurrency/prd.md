# Ghost channel concurrency hotfix

## Goal

Root-cause and eliminate channel/Key/pool concurrency that remains visible after its request ends or after its owning node restarts, while preserving live owners on every other healthy node. Manual refresh is only an operations fallback and must never mask inaccurate accounting.

## Requirements

- Trace all five relevant duties separately: rolling-window rate limiting; channel-wide admission/count; selected-Key pool admission/count; Key-group pool admission/count where the checked-out branch supports groups; cross-node Redis lease authority and sampling. Do not merge their limits, keys, owners, or display denominators.
- Every acquired lease has one identifiable owner and one terminal release covering success, upstream error, cancellation, timeout, panic, retry, WebSocket reuse, and shutdown. Delayed renew/release from an old attempt cannot recreate or delete a successor.
- A Responses WebSocket connection may remain open while idle, but its concurrency lease exists only during one active `response.create` turn. Release it on every terminal/error/cancel exit; reacquire before the next turn on the still-pinned channel/Key. Empty idle sessions report zero immediately.
- `releaseUnlimited` and its bounded failed-release retry remove the canonical owner, any telemetry alias, marker, and node index record; retained detached continuations remain counted until their final holder closes.
- Leases for channel, Key and supported Key/group pools carry stable `NODE_NAME` plus process `boot_id` ownership in an expiring per-node/per-boot index. Redis server time is authoritative. Startup claims the new boot and removes only this same node's prior boot owners before the HTTP server starts. Other node names and their live owners are never deleted. Lost renewal/release replies cannot resurrect old ownership. No new SQL drain gate or durable SQL owner is introduced.
- A hard-stopped node without restart is reclaimed by lease expiry: no more than the configured 30-second lease TTL after its last confirmed renewal. A normally completed request releases synchronously; release retry is owner-scoped, bounded to the last confirmed expiry / one lease TTL safety window, and never resets a whole channel/pool set.
- Redis samples count live ZSET ownership using Redis `TIME`; normal observation refreshes only the displayed sample. It does not invent zero after a coordinator/sample error and does not depend on the administrator pressing Refresh.
- Audit every production Acquire/queue-grant caller and all `retainCountingHandle` paths. Existing capacity limits, limiter windows, retry policy, selected Key identity, group semantics, accounting and response behavior stay unchanged.

## Acceptance Criteria

- [ ] A deterministic Redis regression seeds or creates 101 channel owners, Key owners and supported pool/group owners, all with node/boot identity. Same-node restart reaps exactly the old boot; another live node's count remains unchanged and admission never exceeds the configured cap.
- [ ] Normal finite, unlimited/counting, Key and supported group leases immediately read as zero after terminal release, including an attributed alias and marker; a forced initial ZREM failure is cleaned by bounded exact-owner retry.
- [ ] A deliberately delayed old heartbeat/release after restart cannot recreate the old member, re-inflate the display or delete a new boot/successor/other-node owner.
- [ ] A SIGKILL-equivalent/non-renewing owner is excluded/reaped within 30 seconds of the last confirmed Redis renewal. An active heartbeat remains counted and is never reaped by another node's restart.
- [ ] Responses WS test holds the client socket open after a completed turn and observes channel+Key live count zero; a second turn reacquires the same pinned allocation, remains counted while active, and returns to zero at terminal. Idle upstream close, client cancel, failed dial, panic and session shutdown all release exactly once.
- [ ] Tests preserve nonzero live work: 101 live owners remain counted until release/expiry; cleanup of one boot leaves all other boot/node owners and a successor untouched.
- [ ] Existing cross-layer UI uses the channel/Key samples (unavailable is not zero), displays each layer's proper limit, and does not overlay stale client cache over a successful latest sample. No frontend code change is needed unless source audit demonstrates one.
- [ ] Review handoff records exact reproducer, causal chain (holder → renewer → release → Redis owner/pool/index → reader/UI), TTL/cleanup bounds, layer-by-layer remaining counts, and named regression cases. Run only `git status` and `git diff --check` locally per latest urgent instruction; do not run verify, go test, Vitest, Rsbuild, full build, or push. GitHub Actions executes the full matrix after Codex review.
