# PRD — Manual concurrency refresh as a safe fallback

## User requirements

- Add an administrator operation and visible channel-toolbar button to reconcile and refresh live concurrency readings without changing admission limits, ownership, queue tickets, or configuration.
- Refresh is a fallback, not the correctness mechanism. Counts must remain exact through per-node restart cleanup, finite-lease expiry, and the existing acquire/renew/release lifecycle.
- Share Team 5's `node_name + boot_id` owner identity and stale-boot proof. Do not invent a second Redis lease/member encoding or a parallel write path. Manual repair may remove only expired members or precise members belonging to an authoritative superseded/dead boot; it must never delete a healthy node's active channel, Key, named-group, or unlimited-count owner.
- Keep existing `GET /api/channel/concurrency` and its 200-ID limit unchanged. A manual refresh must reconcile site-wide indexed lease ownership and refresh every currently displayed channel sample, including visible channel details and consumers of per-Key / group readings. A page with 201+ channels must be handled as bounded batches, not truncated.
- Redis failures and incomplete samples remain explicitly unknown/failure; never report success with fabricated zeroes or silently fall back to local counts for a cluster sample. Without Redis, preserve instance-scoped reads and do not attempt cluster cleanup.
- The operation requires `ChannelOperate` server-side authorization and the matching frontend permission. Cover unauthenticated, ordinary-user, read-only administrator, authorized operator, and root cases.
- The toolbar action is prominent, has pending/loading and duplicate-click protection, reports success/failure with toasts, and does not let late requests overwrite newer query results after a page/channel/session change.
- Add focused backend regressions, Vitest coverage, and Playwright E2E. Preserve release handoff name `handoff-20261217-concurrency-refresh.md`; do not commit or push.

## Acceptance criteria

1. `POST /api/channel/concurrency/refresh` runs the shared safe reconciliation path and returns a bounded, value-free summary; it never accepts caller-supplied Redis keys, owner IDs, node names, or boot IDs.
2. Existing `GET /api/channel/concurrency` contract and 200-ID bound remain unchanged. A dataset of 201+ channels is refreshed/re-read over multiple bounded batches, and all items are present.
3. With real Redis, expired members are reaped using Redis server time from all indexed channel / pool ZSETs; active owners from the current boot and other healthy nodes, including unlimited counters, remain. A confirmed superseded boot is purged only by its exact node/boot ownership index. Unknown/missing/failed boot evidence is not treated as proof of death.
4. Concurrent renewal/acquire/release and repeated manual refresh preserve valid owners, pool membership, live totals, and idempotent results. No database row locks/transactions are introduced on request or refresh hot paths.
5. Redis unavailable / malformed index / incomplete telemetry yields an error or unavailable sample, never a success-shaped zero. Redis-disabled mode remains instance-scoped and non-destructive.
6. Authorization matrix proves only ChannelOperate/root can invoke the operation; GET remains ChannelRead and existing access-token scope behavior is preserved.
7. Vitest proves pending/duplicate-click behavior, success/failure toast, active channel/detail/Key/model-route invalidation, 201+ batching, and stale-response/session/page race safety.
8. Playwright proves the real toolbar operation refreshes the embedded frontend's visible channel, open details and Key/model-routing data, exposes loading and success/failure, and does not leak through insufficient permissions.
9. Seven locale files contain natural translations for every new UI key. Do not edit `web/scripts/add-missing-keys.mjs`.
10. Final handoff distinguishes authored coverage from executed results. Local product tests/builds are not run; only `git status --short` and `git diff --check` are run after implementation. CI owns full tests, real Redis, three-database and browser execution.

## v2 review remediation checklist (2026-12-17)

- [x] P1-1: Remove ownerless sorted-set test indices with `DEL`, never `ZRem` without a member.
- [x] P1-2: Model copy-only A1 accurately: delete full A1/expired indices, remove A1 from total and the non-target replica, preserve B everywhere, and assert A1's complete index is absent before POST.
- [x] P1-3: Separate entity/index healthy-owner checks from the current-fence assertion so missing/malformed fences can be asserted unchanged or absent.
- [ ] P1-4: Advance miniredis TTL and `TIME` together across the original expiry and invoke the shared `ReconcileChannelCapacity` from the renewal test.
- [x] P1-5: Bind Multi-Key status requests to user/role/session and channel operation permission; revoke permission aborts the request and clears loading/data.
- [x] P1-6: Declare `shared`/`keys` sample types and fail refresh on malformed or unavailable requested samples while accepting real zero values.
- [x] P1-7: Supply complete `channel_info` fixtures and separate same-channel refresh from channel-switch cancellation assertions.
- [x] P1-8: Use browser-issued ordinary-user and read-only-admin sessions to assert `/403`, API `/403`, disabled/no button, and remove created users.

## Out of scope

- Any new admission/renewal/release implementation or alternate owner encoding.
- Blind reset/delete of arbitrary counters, channel limits, queue tickets, policy state, or healthy node owners.
- Database schema/migration changes.
- Changes to Key/group display semantics owned by Team 6 p42; this task invalidates and consumes those existing read contracts.
- Git commit/push/PR/CI operations.
