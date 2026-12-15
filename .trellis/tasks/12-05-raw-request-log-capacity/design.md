# Design: raw request log capacity retention

## 1. Problem statement

`log_request_details` stores the client input allowlist for a request (no headers, no media, no upstream response). Today it is reclaimed on a **time basis only**: `service/log_request_content_cleanup.go` runs on the master node every 10 minutes and sweeps at most 100 rows per pass through `model.ExpireLogRequestDetails` (day retention) and `model.CleanupLogRequestDetails` (orphans). Nothing bounds the table's **occupied disk**. A busy deployment with a generous day retention will fill the log volume.

This design adds a **capacity ceiling** that removes the **oldest** rows until the table is back at or below the limit, runs alongside day retention, and **actually returns space to the filesystem** on every supported engine.

The brief's constraints, as technical boundaries:

| Brief wording | Technical boundary |
| --- | --- |
| `log_request_details` stores only client input; no headers, media, upstream response | The capture allowlist in `common.RequestContentSnapshot` is unchanged. This task adds no field, no capture path, no upstream response. Any change to the column set is out of scope and requires its own task. |
| Cleanup is day-based only today, no capacity ceiling | A new option `log_setting.request_content_max_bytes`-style capacity key is added next to the existing retention keys (`setting/operation_setting/log_setting.go:11-15`). |
| New setting: max occupied space (3GB / 5GB / 10GB …) | `int64` bytes, validated server-side. Decimal GB inputs are the UI's concern; the stored unit is bytes. |
| Over the limit, delete the oldest data and fall back under the limit | Oldest-first ordering by `created_at` then `ref` (the existing sweep order already uses `Order("checked_at, ref")`; the capacity path orders by `created_at`). |
| Continuous rolling overwrite; never fill the disk | The sweep is incremental and resumable: a bounded batch per tick, re-checked against live usage, never a single unbounded `DELETE`. |
| Must truly free disk | Per-engine reclamation, section 4. A `DELETE` alone is explicitly **not** accepted as "freed". |
| Settings page shows current usage and limit | A read-only, admin-only status endpoint plus two fields in the existing maintenance log-settings section. |
| Coexists with day retention; whichever triggers first wins | One sweep evaluates both cutoffs; the effective cutoff is `max(dayCutoff, capacityCutoff)` where capacityCutoff is derived from the oldest rows needed to get under the limit. A row is deleted if it is older than either trigger. |
| No upstream response recording added | The capture path and its allowlist are untouched. |

## 2. Existing code this design extends (evidence)

| Concern | Current location |
| --- | --- |
| Sweep loop, master-only, 10 min tick, batch 100 | `service/log_request_content_cleanup.go` |
| Day retention cutoff + orphan cleanup | `model/log_request_detail.go:749` `CleanupLogRequestDetails`, `:764` `ExpireLogRequestDetails` |
| Per-row reclamation | `model/log_request_detail.go:740` `deleteRequestContentDetail` |
| Protection ledger (phases, writer fence, lease) | `LogRequestContentProtection` in `model/log_request_detail.go` |
| ClickHouse table DDL | `model/log_request_detail.go:196-208` |
| ClickHouse log TTL management | `model/main.go:490-537` |
| Option keys + validation | `setting/operation_setting/log_setting.go:11-100` |
| Settings UI schema + submit mapping | `web/src/features/system-settings/maintenance/log-settings-section.tsx:58-140` |
| Settings type map | `web/src/features/system-settings/types.ts:431-435` |
| DB type detection | `common/database.go:5-40` (`UsingLogDatabase`) |
| Hosted matrix invocation | `.github/workflows/ci.yml:846` |

The capacity feature reuses all of the above; it adds one option, one accounting query surface, one reclamation strategy per engine, and UI fields.

## 3. Data model and accounting

### 3.1 No new table

Capacity accounting is derived, not stored:

- **Occupied bytes** = `SUM(captured_bytes)` over `log_request_details` for the log store, plus the engine's per-table overhead where the engine can report it.
- `captured_bytes` already exists on `LogRequestDetail` and in the ClickHouse DDL, so the number is available without a schema change.

A cached figure is kept in process memory and refreshed per sweep tick, so the settings page never runs an expensive aggregate per request.

### 3.2 Migration

- **Additive only.** No column, index or table change is required for the core feature. If the engine-side reclamation needs a helper table (ClickHouse partition bookkeeping), it is created by `CREATE TABLE IF NOT EXISTS` in `MigrateLogRequestDetails`, mirroring the existing ClickHouse DDL branch.
- Startup must be idempotent and must run twice. Missing helper objects on a read-only replica must not fail startup.
- The release-migration probe must still see the pre-existing tables; the capacity feature adds nothing the probe has to assert beyond "the option key exists and the table shape is unchanged".

### 3.3 Option

- New key `log_setting.request_content_max_capacity_bytes` (exact name frozen when the controller task starts; the settings key naming must match the existing `log_setting.*` family).
- `0` disables the capacity ceiling, preserving today's behaviour exactly (R4-style regression safety).
- Validation is server-side in `ValidateLogStorageOption`: integer bytes, non-negative, upper bound on the same order as `common.RequestContentMaxMaxBytes` × a documented row multiplier, so a typo cannot disable the feature silently.
- Options are only ever sent as raw values; no clamping is added on the read path.

## 4. Per-engine real space reclamation

`DELETE` frees pages for reuse but not disk. Each engine gets an explicit, bounded reclamation step that runs **after** a batch of row deletions:

### 4.1 SQLite

- The log store is a file; deleted pages stay in the freelist.
- Reclamation: `PRAGMA incremental_vacuum` when `PRAGMA auto_vacuum = INCREMENTAL` is enabled, otherwise `VACUUM`.
- `VACUUM` rewrites the whole file and needs exclusive access, so it **must not** run while relay writers hold the DB. Policy: run at most once per sweep, only when freed bytes exceed a threshold, inside the existing cleanup timeout, and skip (not fail) if the log DB is the same handle as `DB` and a writer is active.
- SQLite has no `FOR UPDATE`; the existing `lockForUpdate` helper already returns the tx unchanged there.

### 4.2 MySQL / InnoDB

- `DELETE` leaves free extents inside the tablespace.
- Reclamation: `OPTIMIZE TABLE log_request_details` (rebuilds and releases extents) with `innodb_file_per_table` assumed, as in the standard deployment.
- `OPTIMIZE TABLE` is a blocking rebuild. Policy: only after a capacity sweep that deleted rows, at most once per sweep, guarded by the same instance-level lock as the sweep so two nodes cannot rebuild concurrently.
- The minimum supported MySQL 5.7.8 must be exercised; `OPTIMIZE TABLE` syntax is available there.

### 4.3 PostgreSQL

- `DELETE` marks tuples dead; space returns to the table, not the OS.
- Reclamation: regular `VACUUM` is automatic; the capacity path issues `VACUUM (ANALYZE) log_request_details` after deletions. `VACUUM FULL` is explicitly **not** the default because it takes an exclusive lock and rewrites the table; it is only considered when the table has grown past a documented threshold **and** the sweep holds the exclusive reclamation lock.
- `VACUUM` cannot run inside a transaction block; the reclamation step runs on its own connection/handle, outside the row-deletion transaction.

### 4.4 ClickHouse

- `ALTER TABLE ... DELETE` is a mutation: it does not release disk and is asynchronous. The existing code already uses `SETTINGS mutations_sync = 1` for correctness of visibility, which is **not** space reclamation.
- Reclamation: `OPTIMIZE TABLE log_request_details FINAL` (merges parts and drops fully-expired parts) after the mutation completes. Because the table is `PARTITION BY toYYYYMM(toDateTime(created_at))`, whole-month eviction can additionally use `ALTER TABLE ... DROP PARTITION` once every row in the partition is older than the effective cutoff, which is both cheaper and truly frees disk.
- `DROP PARTITION` is chosen only when the partition's newest row is provably older than the cutoff (checked with a bounded aggregate), never guessed.
- ClickHouse is a *log store only*; the protection ledger lives in `DB` (`requestContentStore(DB, ctx)`), so ledger operations keep working when the log store is ClickHouse.

**Acceptance for "real reclamation"**: the hosted matrix asserts the freed-disk effect through each engine's own reported size after reclamation, not through a `DELETE` row count.

## 5. Cleanup algorithm

### 5.1 Trigger selection (first-to-fire wins)

Per sweep, on the master node only (same `common.IsMasterNode` gate as today):

1. Read `(usageDays, contentDays)` from `operation_setting.LogRetentionDays()` and the capacity option.
2. Compute `dayCutoff = now - contentDays*86400` when `contentDays > 0`.
3. Compute `capacityCutoff` from accounting: order candidate rows by `created_at ASC`, accumulate `captured_bytes` until the running total exceeds `occupied - maxCapacity`; the `created_at` of the last accumulated row is `capacityCutoff`. If `occupied <= maxCapacity`, the capacity trigger is inactive.
4. `effectiveCutoff = max(dayCutoff, capacityCutoff)` over the **active** triggers. Inactive trigger = `-1`.

This makes the two triggers strictly cooperative: a day-triggered sweep never resurrects capacity-overflow, and a capacity-triggered sweep never keeps rows the day rule would delete.

### 5.2 Bounded, resumable, oldest-first

- One batch = existing `logRequestContentCleanupBatch` (100), reused rather than introducing a second constant.
- Candidates are selected with `Order("created_at, ref")` and `Limit(requestContentSweepLimit(limit))`.
- Every pass re-reads accounting; a pass that cannot reach the ceiling (because protected rows were skipped) leaves the remainder for the next tick instead of spinning.
- Resumability: nothing is checkpointed; the next tick re-derives the cutoff. A crash between delete and reclamation simply means the next tick reclaims again — the reclamation step is idempotent per engine.

### 5.3 Concurrency with writers

- Row deletion reuses the existing protection ledger contract: only `phase IN (ready, retired)` rows with `writer_until <= now` are eligible. A row a relay is still writing keeps its `writer_until` fence and is skipped, exactly as `CleanupLogRequestDetails` does today.
- Capacity accounting reads `SUM(captured_bytes)` without a lock; a freshly-written row simply raises the figure, and the next tick sees it.
- Reclamation is serialized by a process-level mutex plus the master-node gate. Multi-node: only the master reclaims; other nodes do not run `VACUUM`/`OPTIMIZE`/`DROP PARTITION`.
- Lock order: no new lock is taken while holding `channelSyncLock` or any relay lock; the sweep keeps its own timeout (`logRequestContentCleanupTimeout`, 5 minutes) so a slow reclamation cannot stall the loop.

### 5.4 Failure behaviour

- Accounting failure: log via `common.SysError`, skip the capacity trigger this tick, keep day retention running. A missing helper table must not disable cleanup.
- Reclamation failure: log, keep the deleted-row state (data is already gone), retry on the next tick.
- Never delete more than the batch in one transaction; never delete protected/live rows.

## 6. Settings page data flow

```
option GET (existing)        -> log_setting.request_content_max_capacity_bytes
                               (form default value, existing schema map)
status GET (new, admin-only) -> { used_bytes, limit_bytes, oldest_created_at,
                                  last_sweep_at, last_reclaimed_at,
                                  engine, reclaim_supported }
option PATCH (existing)      -> validates new key via ValidateLogStorageOption
```

- The status endpoint lives with the existing maintenance/log settings API surface, uses `authz` admin gating, and is read-only. It must not expose keys, payloads or user data — only byte figures and timestamps.
- `used_bytes` is the last accounting snapshot; the response carries its timestamp so the UI states what the number covers rather than hedging.
- `reclaim_supported=false` is reported for the SQLite-shared-handle case where `VACUUM` is skipped; the page then states that reclamation is deferred.
- The section reuses the existing `log-settings-section.tsx` form and its zod schema; the new field is added to `types.ts:431-435`'s map and to all 7 locales.
- No new page, no new route file; the section is the existing maintenance tab.

## 7. Hosted CI acceptance

All verification happens on GitHub Actions for the exact pushed SHA. No local build, test, format or DB probe.

| Gate | What it must prove |
| --- | --- |
| Go unit tests, `log_request_detail_test.go` / existing log suites | accounting math, oldest-first ordering, `max(day, capacity)` interaction, idempotent repeated sweep, inactive-when-zero |
| Real engine matrix (SQLite / MySQL / PostgreSQL / ClickHouse), following the `.github/workflows/ci.yml:846` selector pattern | real space reclamation on each engine, observer size decreasing after the reclaim step, DELETE-only not accepted |
| Migration | fresh install, upgrade from the latest release, startup twice, all idempotent |
| Concurrency | writer still holding a fence is skipped; parallel sweeps do not double-delete or double-reclaim |
| Frontend | `log-settings-section` renders usage/limit, 7 locales complete, existing log-settings test extended (no new test file) |
| Formatting/lint | hosted formatter artifact applied; no local formatter run |

## 8. Out of scope

- Changes to the capture allowlist, request detail columns, or any upstream-response capture.
- Per-user or per-model capacity quotas.
- Compression or archival of evicted rows.
- Cross-group or cross-node reclamation coordination beyond the master-node gate.
- Changes to the existing usage-log (`logs`) table retention.

## 9. Rollback

- Set the capacity option to `0`: behaviour returns to day-retention-only. No schema change to revert.
- Reverting the code leaves any ClickHouse helper table unused and harmless.
