# Design — ghost channel concurrency hotfix

## Boundary

Only the requested worktree `E:\MyNewProjects\Temp\new-api-fix-ghost-concurrency-20261217` on `fix/ghost-channel-concurrency-20261217` is editable. No main-checkout edits, commit or push. Root PRD records the new request; this child owns the isolated hotfix. Team 5/Team 6 must use the same Redis owner/index encoding defined here; pending `team5-lead-guidance.md` is not in the notes folder at planning time and must be reconciled when delivered.

## Five separate duties

1. Time-window rate limiting: existing global/web/critical/search/login buckets; their fixed-window/sliding-window keys do not represent concurrency and are untouched.
2. Channel pool: one live request lease in `new-api:channel-capacity:<channel>`; positive cap admission is shared Redis authority.
3. Key pool: a positive Key override has its own `new-api:channel-capacity-pool:<channel>:<entry>` set plus channel total attribution; inherited Keys use channel pool; zero/unset counts but does not reject.
4. Key group: map to the exact pool key/identity selected by the existing allocation/group resolver. This base currently exposes an entry-ID `channelCapacityPool`; do not invent a second group source or claim named-group support where the branch lacks it. The owner index must be generic enough to include every capacity ZSET used by a real group-enabled integration.
5. Cross-node coordination/display: Redis `TIME`, live scored owners, one node/boot index and fail-closed coordinator state. Channel and Key readers remain projections of the same owners; query/UI freshness is not a cleanup mechanism.

## Ownership contract

- `bootID` is generated once per process and paired with the stable configured `common.NodeName` (hostname fallback already documented in common). Boot identity is metadata only; SQL channel/participant rows never gate admission.
- Per-node current-boot key fences all new grants and renewals. Per-node/per-boot ZSET indexes contain tuples `{channel_id, pool_id, owner}` scored at the same Redis server expiry as the capacity owner. Index owner identity is immutable even when a queued lease's displayed Key attribution gains an alias.
- Every acquire/renew Lua call checks the current boot fence and atomically updates both capacity owner sets and its owner index. Release Lua removes exactly the attempt's owner(s) and index tuple. A lease cannot be revived after a boot claim changes.
- Startup (after Redis PING, before any HTTP listener) atomically claims the new boot, records prior boot IDs for this same `NODE_NAME`, and reaps them in bounded batches. Each old tuple is removed only from its channel and associated positive pool ZSET; its marker/probe is removed only when the exact owner still matches. Other node names/boot IDs are untouched. Keep cleanup progress discoverable if the process stops mid-purge; complete old boot records only after their indexes are empty.
- Normal release executes synchronously. If the coordinator rejects/loses the reply, an exact-owner retry worker runs only through the last confirmed lease expiry / one TTL maximum, deleting index/owner/marker alias, never a whole capacity key. The ZSET score itself guarantees automatic exclusion at 30s if Redis is unreachable.
- `releaseUnlimited` joins its renewer before snapshotting owners and removes `redisOwnerMembers()` plus index and marker. Counting handles stay alive until all detached producers release.

## Responses WebSocket

- The upstream socket and per-request admission lease have different lifetimes. Retain the physical socket and pinned target identity between Responses requests. Attach `targetLease` only while a turn is active.
- First turn: acquire before preprocessing/dial, transfer the same lease to the target during the turn, and release/clear the target lease from the turn's deferred completion after terminal settlement. On dial/write/error/panic the existing pending lease defer releases it.
- Reused turn: restore and validate the existing pinned channel/allocation first; acquire that exact selected allocation before preprocessing/writes, attach it to the existing target, and release it at that turn's completion. Never select a sibling Key for a pinned socket.
- Idle upstream EOF/close shuts down the session; shutdown atomically detaches and releases only its current target lease. The reader identity check remains. It must not close/release a newer turn by reading an unguarded mutable pointer.
- Lease `AfterFunc` is unregistered on each release. Session shutdown and turn-completion may race; `Release` remains idempotent and target clearing compares both socket and lease identity.

## Scope exclusions

No migration, GORM/SQL row lock, billing formula, request-rate-limit change, provider/account credential change, frontend text/locale or reusable UI component change. Do not retain a DB boot/drain barrier. If named Key groups are not represented on this branch, record that integration dependency for Team 6 and do not fabricate them.
