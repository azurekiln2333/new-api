# Implement: raw request log capacity retention

Companion to `design.md` and `prd.md`. Every rule below is a boundary from the brief, restated as something a reviewer can check.

## 0. Ground rules for every worker

- Read `AGENTS.md`, `web/AGENTS.md`, `prd.md`, `design.md` and this file before editing.
- **No local build, test, lint, format, typecheck or DB probe.** All verification runs on GitHub Actions for the pushed SHA.
- Edit only files you own. To change a peer's file, message the owner; do not edit across the boundary.
- No new files under `docs/` or `plugins/`; no README/changelog in plugin directories.
- All JSON goes through `common.Marshal/Unmarshal/DecodeJson`. No direct `encoding/json` calls in business code.
- Every new UI string goes into all 7 locale files through the existing translation script; no hand-written locale JSON.
- Database code must work on SQLite, MySQL >= 5.7.8, PostgreSQL >= 9.6 and ClickHouse for the log store.

## 1. Ownership split

| Owner | Files | Deliverable |
| --- | --- | --- |
| A (backend core) | new `model/log_request_capacity.go`; `model/log_request_detail.go` reclamation entry only | accounting query, effective-cutoff computation, bounded oldest-first deletion, per-engine reclaim step |
| B (settings/options) | `setting/operation_setting/log_setting.go` | new capacity option key, struct field, default `0`, `ValidateLogStorageOption` branch |
| C (controller/API) | new `controller/log_request_capacity.go`; `router/*` route rows only | status endpoint (used bytes / limit / timestamps / engine) with admin gating |
| D (sweep wiring) | `service/log_request_content_cleanup.go` | call the capacity path from the existing tick, master-only, keep the 5-minute timeout |
| E (frontend API/types) | `web/src/features/system-settings/types.ts`, the maintenance settings API module | typed client for status + new option key |
| F (frontend UI) | `web/src/features/system-settings/maintenance/log-settings-section.tsx` | limit input, current usage display, reclamation state wording |
| G (locales) | `web/src/i18n/locales/*.json` via script | 7 locales |
| H (tests) | existing `model/log_request_detail_test.go` and the CI selector row | accounting, ordering, interaction, idempotency, real-engine reclamation |
| I (review) | read-only | checklist in section 6 |

Dependencies: A freezes the accounting signature before C, D and H; B freezes the option key before E and F; G waits on the final string list from C/F.

## 2. Steps

- [ ] A: accounting + effective cutoff + bounded deletion. Freeze signatures:
  - `logRequestCapacityStatus(ctx) (usedBytes int64, err error)`
  - `effectiveLogRequestCutoff(ctx, now int64, dayCutoff int64, maxBytes int64) (int64, error)`
  - `reclaimLogRequestStore(ctx) error` (per-engine, idempotent)
- [ ] B: option key + validation + default.
- [ ] C: status endpoint + route + admin gating.
- [ ] D: wire into the existing sweep tick.
- [ ] E/F: settings UI fields and data flow.
- [ ] G: locales.
- [ ] H: hosted tests and matrix selector.
- [ ] I: review pass; fix findings.
- [ ] Push and open the PR; wait for hosted green on the exact SHA.

## 3. Technical boundaries checklist (reviewable)

**Capture scope unchanged**
- [ ] No field added to `common.RequestContentSnapshot` or `LogRequestDetail`.
- [ ] No header, media or upstream-response capture path added.
- [ ] The allowlist test that guards the stored fields still passes unchanged.

**Trigger interaction**
- [ ] With the capacity option `0`, behaviour is byte-identical to today (day retention + orphan sweep).
- [ ] `effectiveCutoff = max(dayCutoff, capacityCutoff)` over active triggers only; inactive trigger is `-1`, never `0` (a `0` cutoff would delete everything).
- [ ] A `contentDays == 0` deployment still applies the capacity trigger.
- [ ] A capacity trigger never keeps rows the day rule would delete.

**Deletion**
- [ ] Oldest-first by `created_at, ref`; bounded by the existing `logRequestContentCleanupBatch`.
- [ ] Only `phase IN (ready, retired)` with `writer_until <= now` is eligible; live writers are skipped.
- [ ] Batch size reuses the existing constant; no second limit constant introduced.
- [ ] Sweep is resumable: no checkpoint, next tick re-derives the cutoff.
- [ ] A sweep that cannot reach the ceiling stops instead of spinning.

**Real space reclamation (DELETE alone is not accepted)**
- [ ] SQLite: `incremental_vacuum` when enabled, else `VACUUM`; skipped (not failed) when the log handle is shared with `DB` and a writer is active.
- [ ] MySQL: `OPTIMIZE TABLE` after a deleting sweep, at most once per sweep, serialized.
- [ ] PostgreSQL: `VACUUM (ANALYZE)` outside any transaction block; `VACUUM FULL` only past the documented threshold under the exclusive reclaim lock.
- [ ] ClickHouse: mutation with `mutations_sync = 1` for visibility **plus** `OPTIMIZE ... FINAL` and, when a whole monthly partition is fully older than the cutoff, `DROP PARTITION`.
- [ ] No engine's "freed" claim rests on a row count.

**Concurrency**
- [ ] Reclamation serialized by a process mutex; master-node gate kept (`common.IsMasterNode`).
- [ ] No new lock acquired while holding `channelSyncLock` or relay locks.
- [ ] The 5-minute sweep timeout still bounds the whole tick, reclamation included.

**Security**
- [ ] Status endpoint requires channel/log admin read permission; no secrets, keys, payloads or user data in the response.
- [ ] No SQL or bound payload printed, even under `DB.Debug` (the store already uses `logger.Discard`).

**Database portability**
- [ ] No dialect-specific SQL outside explicit `common.UsingLogDatabase(...)` branches.
- [ ] `commonGroupCol` used for the reserved `group` column if any query touches it.
- [ ] Raw SQL quoting respects PostgreSQL `"col"` vs MySQL/SQLite `` `col` ``.

**Migration**
- [ ] Additive only; `CREATE TABLE IF NOT EXISTS` for any ClickHouse helper.
- [ ] Fresh install, upgrade from the latest release, and startup twice all pass.
- [ ] A missing helper object on a replica does not fail startup.

## 4. Tests (hosted only)

Extend the existing suite; do not add a new Go test file for this small feature unless the matrix needs one function.

| Case | Asserts |
| --- | --- |
| Accounting math | `SUM(captured_bytes)` matches a seeded fixture exactly; empty table is `0` |
| Oldest-first eviction | with a fixed fixture, the deleted `ref` set is the oldest N by `created_at, ref` |
| Trigger interaction | day-only, capacity-only, both active (capacity older and vice versa); `max(...)` selects correctly |
| Zero option | capacity `0` keeps today's behaviour |
| Idempotency | running the sweep twice with no new rows deletes nothing the second time |
| Writer fence | a row with `writer_until > now` survives |
| Reclamation | per-engine observer size decreases after the reclaim step; a DELETE-only path would fail the assertion |
| Migration | matrix migrates twice; upgrade path keeps existing rows |
| Settings UI | usage/limit render, 7 locales complete, existing log-settings test extended |

CI selector: follow `.github/workflows/ci.yml:846` — add the new matrix test name to the existing `-run '^(...)$'` group for the log/retention suites, matching how `TestModelChannelPriorityDatabaseMatrix` was added.

## 5. Frontend data flow

- Option value loads with the existing `defaultValues` map; the new key joins the zod schema next to `request_content_max_bytes`.
- Usage and limit come from the new read-only status endpoint, rendered as what the numbers cover (e.g. "Used 3.2 GB of 5 GB, measured {time}"), not as a warning.
- Unknown/unavailable readings are stated as what they are ("usage measured {time}"), never coerced to `0`.
- Submit sends the option key with the existing bulk PATCH; no new mutation shape.

## 6. Review checklist

- [ ] With capacity `0` routing/log behaviour is unchanged.
- [ ] The stored field allowlist is untouched.
- [ ] Every engine has an explicit reclaim step; none is DELETE-only.
- [ ] No unbounded query or deletion; every query has `Limit`.
- [ ] `max(...)` cutoff never collapses to `0`.
- [ ] Reclamation is bounded by the sweep timeout and serialized.
- [ ] Master-only gate preserved; replicas never reclaim.
- [ ] Status endpoint is admin-gated and leaks nothing.
- [ ] 7 locales complete; no defensive wording.
- [ ] Hosted matrix, migration probe and frontend checks green on the exact pushed SHA.

## 7. Rollback

- Set the capacity option to `0`; behaviour returns to day-retention-only.
- Reverting the code leaves any ClickHouse helper table unused and harmless. No data migration to undo.
