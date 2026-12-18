# Design: audit ownership boundaries, repair demonstrated defects

## Authority

Current baseline is `8c72298c4` (PR177 merge). Current `pi-rules.md` and the 2026-12-17 speed order supersede older task notes. This is an assigned worker task, not root Git/CI coordination. No main checkout writes, commit, push, CI rerun or cancellation.

## Boundary and data flow

Read the full requested service/middleware files, complete matching tests, and direct callers/callees before changing sensitive ownership paths. Trace request-limit identity separately from capacity identity. For capacity follow allocation -> one resolved pool -> owner token -> aggregate/pool ZSET -> queue grant -> renewal -> transport-bound release. Counts and admission must use the same live owned records. Check Redis TIME, expiration and renewal semantics, cleanup after an ambiguous response, stable Key entry/group identity, local fallback and emergency bypass, and graceful waiter shutdown.

The smallest required behavior change is each demonstrated invariant violation; no new public option, SQL schema, independent counter or drain policy is planned. Production changes remain in their owning service/middleware file and shared primitives only where a concrete caller requires it. Extend existing `service/channel_capacity_test.go`, `service/channel_wait_test.go` or `middleware/rate_limit_test.go`, choosing the suite matching the actual behavior instead of scattering fixtures. Document only actual contracts in the requested node-coordination spec, replacing superseded SQL participant admission guidance when confirmed by current source/history.

## Five responsibility layers

1. Request rate limiting counts arrivals/success/failures in defined time windows; it is not a concurrent upstream lease and must not share capacity counters.
2. Channel default capacity is the pool used only by inheriting allocations; channel-total telemetry is not an extra independent ceiling.
3. An explicit Key pool isolates the stable allocation entry; explicit zero remains unlimited and omission retains inheritance.
4. A named group is one shared pool for its assigned Keys, overriding their fallback policy without erasing it.
5. Redis coordinates all finite owners/queue tickets with atomic scripts, server time and bounded leases. Local state tracks local lifecycle only and never substitutes for shared authority on Redis error.

Validate and refine this map against full source before finalizing the spec. Preserve current single-node no-Redis semantics unless a demonstrated bug conflicts with an explicit current requirement.

## Restart-precision integration boundary (Team 5 owns implementation)

Team 5 p3W owns boot identity writes, startup purge, graceful shutdown purge, Responses WebSocket lease lifetime and `releaseUnlimited` cleanup. This p41 worktree does not add a second identity, Redis key/member format, bootstrap purge, WebSocket mutation or unlimited-release implementation. It consumes Team 5's documented protocol and checks that finite admission, queued grants, renew and owner-specific release preserve its node/boot identity without cross-node effects. Do not guess an interface: handoff records the exact dependency and any missing export/test as an integration blocker.

The shared protocol must prove that a node starting new boot clears only prior leases for its own `node_name`; another healthy node is never purged. New boot admission remains intact; stale renew/release cannot affect successor members. Expiry is bounded by Redis-time short leases. Team 5's separate regression must cover concurrent starts/late heartbeat/Redis restart, idle Responses WebSocket count 0 after every completed/canceled/failed turn, old-target close fencing, and all unlimited owner sets/indices removed.

Manual refresh is Team 6 p43's fallback projection repair, not the authority: p41 defines no refresh endpoint. It must remove expired members and only generations proven dead by the shared boot authority, then derive current from live lease ownership; no blind reset or unresolved durable counter is occupancy. Team 6 p42 reads those same effective owners for Key/group views. All teams and Codex p30 review share the exact node/boot identity, owner encoding, Redis TIME unit, expiry, fencing and release semantics; document cross-tree source/test dependencies in handoff.

## Compatibility and rollout

Retain option names, stored configuration, key layout and replay contracts unless a demonstrated defect requires a documented compatible change. Never DEL an entire active pool or reset ownership during config/restart. Do not reintroduce SQL hot-path locking, durable active boot gates or long-lived waiter tickets from pre-P0 revisions. Preserve server-side admin rate-limit exemptions and streaming Writer interfaces. Root/Codex own final independent review, batching, CI and release; handoff separates authored tests from executed acceptance.

## Approved non-locking allocation reader

Add `model.ReadChannelKeyEntriesAdmissionSnapshot(ctx, channelID)`: SELECT channel and project stable allocation rows on the same read-only repeatable-read transaction; never `lockForUpdate`, SQL mutation or legacy migration. This consistency level keeps PostgreSQL's two SELECTs on one snapshot. Use SQLite's read transaction without driver-specific unsupported isolation options. Keep `ReadChannelKeyEntriesSnapshot` as the management/migration reader for existing administrative contracts. Capacity policy, enforcement-off validation, diagnostic admission hydration, encrypted-producer eligibility and Codex admission reload consume the non-locking reader. Unmigrated revision-zero traffic fails closed; startup migration and explicit management remain unchanged.

Tests in the existing capacity suite hold a real owning-channel row lock (MySQL/PostgreSQL) or SQLite writer reservation while immediate and queued admission succeed, then mutate a credential on a second connection between snapshot reads to prove coherent old/new projections and later stale-credential rejection. These are authored integration gates; no local executable tests are run under the latest order.

## Confirmed Team 5 interop

`team5-concurrency-contract.md` is canonical. Keep existing total/pool/marker keys, exact int64 attribution suffix and Redis-TIME milliseconds. Canonical members start `c1:<hex UTF-8 NODE_NAME>:<boot UUID>:<attempt UUID>`; owner-index tuples are `cjson.encode({capacity_zset_key, exact_member})`, with matching expiry scores under `new-api:capacity:node:<node_hex>:boot:<boot_uuid>:owners`. The shared `ReconcileChannelCapacity(ctx) (ChannelCapacityReconcileResult, error)` counts removed primary owners once and treats missing fences as unknown, not dead. Source implementation is still Team 5's responsibility. Merge this tree's exact-owner retry edits with its index-aware release primitive, preserving current/retired-boot fences and every primary/pool/marker alias tuple; never replace full files.

## Validation

Only lightweight diff/status plus bounded, touched-package verification if needed through the supplied verify.ps1 wrapper; no full local tests/builds. Redis regressions select miniredis and configured real Redis without requiring an environment service at authoring time. No database change is planned; any new database behavior requires real three-engine verification and explicit handoff gate. No billing/auth change is planned; load applicable mandatory guidance before crossing either boundary.
