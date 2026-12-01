# Implementation and hosted validation plan

## Software acceptance checkpoint — 2026-12-01

This checkpoint supersedes older WIP and validation snapshots below. Hosted
software acceptance passed for PR19 source
`b9818bb2c5375d6540a8d2b6b9ad998c503375fd` / tested merge
`c50ef62630e9e85082902fa5b958a9860afb738b`:
CI 46640884810, integration job 142619413123 (55 steps passed, completed 2026-12-01T12:26:53Z), and locale run 46640884781; startup artifact 15484662418 (35 invocations/seven topologies), foundation 15487151085 (49 required), statistics 15487216358 (184 required/15 suites), auth 15487091784 (57 required); required manifests reconciled with raw results exactly once, without skips, failures or duplicates. The
[parent report](../11-24-console-responsiveness-diagnostics/report.md) is
authoritative for the exact jobs, artifacts, required cases, database versions,
commands and results. The user readiness handoff was delivered at
2026-12-01T12:29Z (root's Chinese user-facing readiness statement). This child is complete for its software scope.
Production import/activation/fencing/cleanup were not performed. The parent
remains in progress through its publication and final handoff gates.

S1–S12 remain the full scope, superseding the historical foundation-only boundary.
The parent report records exact-source real-engine/race/released-upgrade/
separate-store/ClickHouse required-case evidence and the explicit user readiness
handoff. Actual companion image/platform publication is a parent release gate.
Production capacity, old-writer/buffer/source/TTL fencing, import/resume/activation
and cleanup remain separate operator prerequisites/actions; none was performed
by software delivery or advisory proof. Missing history remains partial/unknown.

## Constraints and ownership

- Existing Pi agents implement/review; root coordinates artifacts, final ownership, Git and hosted runs.
- All local tests, builds, formatters, lint/typecheck, database probes and executable validation are prohibited. Source reads/edits, task bookkeeping, Git and remote Actions inspection are allowed.
- Workers are sharing the workspace. Preserve peers' saved edits; no file ownership expansion without root coordination. Never stage/commit/push from a worker.
- Read AGENTS.md and `.agents/rules/billing.md` in full before accounting work; frontend work additionally reads web/AGENTS.md and the project UI/i18n skills when relevant.
- No production deletion/settings/compaction. Parent remains the root coordination task; this child is activated for the accepted foundation.

## Research and design gate

- [x] p2: `research/backend-statistics-inventory.md` — endpoint, filter, event, source and coverage inventory.
- [x] pJ: `research/write-backfill-architecture.md` — concrete source/API proposal saved; residual gates remain explicit.
- [x] p5: `research/schema-claim-contract.md` — schema/claim proposal saved; index/collation/capacity addenda remain pending.
- [x] p6: `research/frontend-statistics-inventory.md` — every dashboard/ranking/model/log-summary UI reader and cache/access boundary.
- [x] p4: `research/architecture-review.md` — independent failure/overlap/cross-store pressure test, frozen.
- [x] Root converges foundation PRD/design, records accepted cleanup/index/text/capacity clauses and scopes later integration gates separately.
- [x] Curated implement/check JSONLs include frozen research and final root overrides. Existing user authorization covers foundation activation.

## First implementation ownership — 2026-11-26

w5D:p4 owns only new `model/usage_event.go`, new `model/usage_event_apply.go`, the primary migration call in `model/main.go`, new consolidated `model/usage_event_test.go`, and existing `model/migration_dialector_test.go`. Read curated context, PRD, design and this plan before edits. Publish exported model signatures early for the next source owner. Freeze and read back before independent review. Do not edit source callers, log writers, readers, scheduler, backfill, cleanup, UI/locales or peer-owned files. Foundation source review will be assigned to a different existing Pi worker; no local checks or Git are authorized to workers.

Root owns exact-SHA hosted workflow coverage including fresh and latest-release migration twice. A passing foundation run is storage evidence only, not whole-task completion or permission to resume cleanup. Next source/read/backfill owners are assigned after the model API is frozen; deployment footprint proof is required before operational activation, not before writing software.

## Ordered delivery

1. Define durable numeric event/projection/coverage schema and APIs. Extend the suitable existing migration/database fixtures; test fresh and latest-release upgrade twice in Actions.
2. Integrate synchronous and asynchronous event writes at the approved durable business boundaries. Keep billing arithmetic and existing CAS/retry semantics intact; cover persistence failure and ambiguous acknowledgement.
3. Implement bounded resumable backfill and explicit legacy coverage transition. Prevent application cleanup from racing uncovered source rows. Exercise same/separate stores and ClickHouse.
4. Migrate all business readers identified in the inventory. Preserve DTOs/filter semantics/privacy where possible. Update frontend only for required coverage/error contracts, shared components and all seven locales.
5. Add end-to-end database assertions that record values, delete source logs, re-read every business surface and replay backfill/events without change or duplication.
6. Independent source review for transactions/identity, overlap/cutover, read parity and access. Resolve concrete findings and freeze owned files before root capture.
7. Root updates specs, commits a coherent snapshot, pushes and runs hosted checks. Fix observed exact-SHA failures through bounded edits; never substitute local checks.

## Hosted gates

Use the existing `.github/workflows/ci.yml` real-engine infrastructure. Final concrete selectors are recorded after test ownership is set; no invented passing test names.

- Root Go formatting/vet/build/test; independent relaykit/tokenkit checks if affected.
- Frontend formatting/typecheck/lints/tests/build if affected.
- Real SQLite, MySQL and PostgreSQL: fresh schema, latest released schema/data upgrade, startup twice, constraints/unique keys and representative data retained.
- Same/separate relational LOG_DB and real ClickHouse: source identity, duplicate/multiple legitimate events, late inserts, interrupted backfill, TTL prerequisites and cleanup readiness.
- Focused race/deterministic concurrent cases for event insert/apply, projections, checkpoints, task CAS and cleanup. No sleep-based synthetic stress tests.
- Required behavioral cases: logs/export off, crash/replay, write/apply failure, raw/Anthropic tokens, zero-token fees, diagnostics, repeated request ID with distinct adjustments/refunds, second-edge filters, historical names/deleted entities and viewer privacy.
- Exact API outcome before/after actual log deletion and second backfill must match for all covered statistics. Log rows/count/export correctly shrink independently.

Record exact final SHA, database versions, commands, result artifacts and any skip. A source review or three-engine test definition is not an executed pass.

## Rollout handoff

Separate software verification from deployment readiness. Provide the all-writer migration order, old-buffer treatment, backfill/readiness/coverage procedure, native TTL prerequisite, backup reference and rollback limits. Inform the user when the implementation and required hosted checks pass; do not perform their later 24-hour production cleanup from this session.

## Foundation source disposition — 2026-11-26

The exact five model paths are saved/frozen and independently SOURCE ACCEPTED by
native `r24_foundation_review`, with no concrete findings. Saved selectors are
`TestUsageEventFoundationDatabaseMatrix`, `TestUsageEventInputBoundsAndIdentity`
and `TestMigrationSchemaStability/usage_statistics_foundation`. No compiler,
database, race or released-upgrade validation ran locally. Root's latest-release
probe/workflow changes receive their separate source review before capture.

The exported API is Prepare/Confirm/Apply with context and Tx variants, plus
bounded `RecoverUsageEventProjections`. Prepare takes finalized facts and
pending/ready state; Confirm takes `UsageEventOutcome{State, EvidenceRef}`. This
does not authorize source promotion during recovery or claim source integration.
The original foundation writer now performs read-only source-integration planning;
all five saved paths stay frozen. Proposed caller/test paths require root handoff
before implementation, especially the R34-owned violation-fee normalization seam.

## Priority integration lanes — 2026-11-27

The user explicitly asked whether statistics independent of logs were complete.
Root confirmed they are not complete, merged or released, and raised this task's
priority. The foundation-only ownership above is historical; the following
explicit assignments now authorize the remaining implementation in the isolated
`D:/My2KProjects/new-api-statistics-20261127` worktree. No production cleanup or
local executable validation is authorized.

- w5D:p4 owns live source capture and optional-log binding, including the saved
  service/controller/relay seams, new `model/usage_source.go`, `model/log.go`,
  `controller/system_task_handlers.go`, `model/usage_event_test.go` and
  `service/text_quota_test.go`. It integrates final reader calls into the two
  log-summary helpers and preserves the independently reviewed R33 LogFilter
  scope semantics. Optional log publication is never the numeric authority.
- Native `hotfix_key_actions` owns new `model/usage_event_read.go`, existing
  `model/channel_usage.go`, `model/usedata.go`, `model/usedata_flow.go`,
  `model/usedata_rankings.go` and suitable existing reader suites. All business
  readers must migrate; retained log rows/count/export remain log-backed.
- w6E:p5 owns bounded historical backfill and coverage, starting with new
  `model/usage_event_backfill.go` and an announced existing source regression
  suite. It publishes coverage/lineage APIs for the reader lane. The frozen
  legacy dashboard baseline must be disjoint from live hours; historical log
  import cannot blindly add overlapping dashboard totals or drop multiplicity.
- Native `finish_r33` reviews only the held root CI/released-upgrade probe and
  foundation migration dependencies while source/read/backfill remain unfrozen.
  Root alone edits coordination records, integrates reviewed deltas, owns Git,
  and runs hosted validation.

Final acceptance still requires actual before/after log-deletion equality for
channel/model/dashboard/flow/ranking/log-summary results, live collection with
logs/export disabled, idempotent replay/backfill and exact-SHA real-engine
validation. Partial source delivery is not this product guarantee.

## Transition review and capture boundary — 2026-11-28

p2 independently conditionally accepted the retained-set extent proof, monotonic
reader retry, empty-model parity and proof-bearing public Install API. The
transition anchor still commits Apply, actual quota_data mirror, exact owned hour
and immutable acknowledgement together. Private synthetic marker seeding exists
only in model test fixtures; service fixtures use a real imported checkpoint.

This acceptance assumes the documented operator-held old-writer/buffer/source/TTL
fence through verification and marker commit. It is not runtime enforcement,
database compatibility, production activation or cleanup authorization. The
released-probe/workflow source review by p6 found no actionable issue in its scope.

Root added the public Install regression to the hosted required-pass verifier.
The transition real-engine matrix and its race run remain mandatory, alongside
source/read/backfill/retention and released-upgrade checks. No local executable
validation was run. The earlier integration-readback research is a historical
finding list; resolved gates are described by the current code and updated
usage-statistics-foundation spec, not by that earlier mutable-tree snapshot.

Remaining operational limits include missing pre-Prepare evidence, externally
managed source/TTL fencing and the bounded oldest-page cleanup scan, which can
retain later proven rows behind an unproved prefix. None permits dropping rows
or claiming complete history. Production cleanup remains paused.

## Final user correction — 2026-11-29

No business statistics endpoint may aggregate diagnostic logs, even before
activation. Remove the three legacy serving branches in `SumUsedQuota`,
`GetChannelUsages` and `GetChannelUsageDetail`; preserve errors for unknown required
facts, retained-source proof and cleanup gates. Independent `quota_data` baseline
readers remain valid sources. Existing transition tests must verify no log access
before/after activation and keep the separate dashboard baseline race contract.

The user also requested historical RPM/TPM curves. Extend the existing stat/self
stat endpoints with optional `include_rates=true`, using ready numeric facts and
bounded grouped reads. Start-anchored buckets return observed per-minute rates;
current summary values remain recent-60-second values. p2 owns the reader/API and
existing log-filter regression; p5 owns existing stats UI/API/tests. Root owns
specification, hosted selectors, locale generation and final integration. No
production activation or cleanup is authorized by this UI/read requirement.

### 2026-11-29 explicit worker session rollover rule
- User instruction: reopen each Pi conversation at 100 model turns; do not keep sending to a capped session or rely on compact as the rollover policy.
- Before rollover, preserve exact worktree, owned paths, saved/frozen changes, remaining work, integration contracts and validation blockers. Stop the old writer; start a new conversation in the same existing Pi pane, restore gpt-6.1-sol, verify the new session, and dispatch only that bounded ownership.
- Root observed session_turn_limit_exceeded in w5D:p4, p6 and pK and initiated /new. Other ongoing writers keep their exclusive paths until frozen or explicitly stopped. Source review is not executable validation; all executable checks remain GitHub Actions only.

## Released statistics availability correction — 2026-11-30

The released `SumUsedQuota` and channel entry points rejected every request until
historical lineage installation, even when ready primary facts already existed.
The reported `usage statistics coverage is not verified` therefore replaced all
usage/RPM/TPM/cache cards with a generic log-load error. Correct the read contract
to serve observed durable subtotals with partial/unknown coverage before historical
activation. Keep activation, retained-set proof, baseline ownership and cleanup
guards separate and unchanged. No serving fallback to logs or automatic production
activation is permitted. Add positive unactivated API/reader regressions, retain
unknown-fact/error cases, and run the exact change in hosted validation only.

Independent review also found that one ready occurrence with unknown cache
metadata rejected the entire summary. Cache-only uncertainty must instead return
null cache/input fields while known quota and raw RPM/TPM remain available. The
UI renders the cache field as unavailable without hiding the known cards. Required
attribution/numeric errors and all storage errors still fail explicitly.

## Coverage notice removal — 2026-11-30

The user explicitly requests removing recurring partial/unknown/retained-history
and previous-period coverage banners from every statistics page. p5 owns the shared
notice removal, its nine consumers and the two existing affected regression suites.
Retain API coverage, unknown-as-dash handling, observed metrics, rate curves and
actual error/retry states. No backend, migration, activation or cleanup change is
part of this UI correction. Root owns independent review, hosted validation and
release; production migration/cleanup readiness remains unverified.

## Retained-log verification surface — 2026-12-01

The requested maintenance view must report whether the currently retained numeric
log rows have exact durable evidence. Old checkpoint success and idempotent
activation replay are not a fresh whole-store check. This feature does not restore
recurring statistics banners and does not authorize production operations.

Use an explicit root-only POST /api/system/tasks/usage-statistics-verify and the
existing persisted system-task runner, polling and history. Task type is
usage_statistics_verify. Optional target_timestamp is a positive exclusive
cleanup cutoff; omitted means the full retained numeric store. Scan bounded pages
of at most 100 consume/refund physical rows, with cancellation and bounded memory.
Capture source kind, observation time, count/range and private relational watermark.
Reuse exact nonmutating ready/applied payload verification plus lineage checks.
Do not call Prepare/Confirm/Apply/import/activate/delete from the verifier.

Public state: source_kind, observed_at, target_timestamp, nullable min_timestamp
and max_timestamp, total, checked, verified, blocked and progress. Result adds
scan_complete, snapshot_verified, source_changed, cleanup_supported,
activation_installed, reason_code and full_history_coverage="unknown". No content,
credentials, source-row IDs or internal watermark appears in public progress.

Missing lineage, unsupported ClickHouse cleanup, mismatched proof, source changes,
errors and incomplete scans never indicate readiness. Snapshot verification is
advisory evidence about the observed set/time, not a distributed source fence or
permission to truncate SQL tables. Final count/extent detects changes it can
observe; same-count mutations are not ruled out by such a check. Guarded cleanup
retains its own per-row proof. Unknown semantic/cache evidence is not automatically
an unimported row, and duplicate physical rows are not distinct usage events.

p2 owns model/usage_event_retention.go, model/log_filter_test.go,
model/system_task.go, service/system_task.go, service/system_task_test.go,
controller/system_task.go and router/api-router.go. p6 owns maintenance
history-log-cleanup.tsx, system-settings api.ts/types.ts and the existing
maintenance/log-settings test. Root owns integration policy declarations,
independent review, seven-locale hosted generation and exact-SHA CI gates.

## 2026-12-01 operator-tool delivery correction

The final cleanup-instruction source audit found that `cmd/usage-statistics` was
implemented but absent from Docker and downloadable release artifacts. Verification
does not import or activate, and the server has no equivalent subcommand. Root
reopened only Dockerfile, Dockerfile.dev, release.yml and docker-fork.yml for
companion packaging while preserving server startup/build behavior. Expected
delivery is `/usage-statistics` in both images and four matching OS/architecture
companions covered by the existing three checksum manifests (eleven release
assets total). Root owns the compiled CLI no-database help check in CI and this
operator guidance. All builds/execution remain GitHub-hosted; no production
import, activation, cleanup or source/TTL fence is acquired by this work.

The utility runs in the application environment, not the `postgres` container.
`activate -h` prints flag usage and exits 1 before initialization; this is the
packaged-artifact help check. Actual inspect/import/resume/activate commands use
the existing bounded protocol, stable namespace/epoch, externally held fence,
exact inspected manifest and quota_data baseline. Packaging alone does not prove
the user's current production logs are imported or safe to delete.
