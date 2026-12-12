# Durable usage statistics foundation

## 1. Scope / Trigger

Use this contract when recording finalized usage facts or projecting them in the
primary database. `usage_events`, `usage_hours`, `usage_channels` and
`usage_channel_models` are additive primary-only tables. The original foundation
contract below also applies to the source, reader and transition integration
described in section 8. Migration creates schema; it does not activate readers.

## 2. Signatures

```go
PrepareUsageEvent(ctx context.Context, input UsageEventInput, initialState UsageEventSourceState) (UsageEventReceipt, error)
PrepareUsageEventTx(tx *gorm.DB, input UsageEventInput, initialState UsageEventSourceState) (UsageEventReceipt, error)
ConfirmUsageEvent(ctx context.Context, receipt UsageEventReceipt, outcome UsageEventOutcome) error
ConfirmUsageEventTx(tx *gorm.DB, receipt UsageEventReceipt, outcome UsageEventOutcome) error
ApplyUsageEvent(ctx context.Context, receipt UsageEventReceipt) error
ApplyUsageEventTx(tx *gorm.DB, receipt UsageEventReceipt) error
RecoverUsageEventProjections(ctx context.Context, limit int) (int, error)
```

`UsageEventOutcome` contains `State` and `EvidenceRef`. The receipt binds canonical
event identity and immutable payload digest. Tx variants use the supplied
transaction throughout; callers own its commit/rollback.

## 3. Contracts

The input is already finalized: stable source identity, event second, historical
filter dimensions, numeric facts, semantic/knownness bits and projection
eligibility. Request ID alone is not an event key. Unknown values differ from
known zero/empty values. Bodies, prompts, credentials and arbitrary metadata do
not belong here. Stored epoch/generation fields are immutable dimensions, not an
implemented lifecycle or a completeness proof.

Prepare accepts pending or ready source disposition and compares the complete
stored identity/payload after insert-or-observe. Replaying Prepare cannot promote
an existing source state. Confirm records only explicit source-owner outcomes;
projection retry cannot infer that billing or a source operation committed.

Apply locks event, channel, channel/model and hourly projections in that order.
Eligible projection increments and the applied-version marker commit atomically;
all additions are checked. Gross consume counts/quota do not decrease for refund
events. Preserve raw prompt/completion and separately derived ranking/cache/input
semantics. Discard attempted-insert IDs before authoritative projection reads.

Recovery selects at most 100 due ready/unapplied rows, invokes Apply and records
bounded retry delay with fixed failure categories. Its returned count means
successful Apply calls, not global coverage. It never resolves pending/unknown
source outcomes or replays wallet/token effects.

## 4. Validation & Error Matrix

Any error returned by a Tx variant requires the caller to roll back the entire
supplied transaction; the caller must never commit a partial attempt. Non-Tx
wrappers own their transaction and roll it back on error. The rollback guarantees
below depend on this caller contract.

| Condition | Result |
| --- | --- |
| Same canonical identity and finalized payload | Idempotent receipt/replay |
| Supplied event key disagrees with identity | Identity conflict |
| Same event identity with changed payload | Payload conflict |
| Apply before source ready | Not-ready error; no projection writes |
| Confirm conflicts with recorded outcome | State conflict |
| Counter overflow or dimension mismatch | Whole transaction rolls back |
| Failure before final projection or marker | No partial committed totals |
| Projection retry after successful apply | No double increment |

## 5. Good / Base / Bad Cases

Good: retain an occurrence ID across retries and confirm from authoritative
source evidence. Base: Prepare a finalized ready fact and Apply it once or many
times with identical totals. Bad: reconstruct event identity from RequestID,
promote pending facts during recovery, or treat missing history as verified zero.

## 6. Tests Required

`TestUsageEventFoundationDatabaseMatrix` covers immutable replay/conflict,
source outcomes, projection failure rollback, overflow, token semantics,
concurrency and caller transaction rollback on real SQLite/MySQL/PostgreSQL.
`TestUsageEventInputBoundsAndIdentity` protects canonical identity/bounds.
The schema-stability test protects fresh/repeated migration, preserved legacy
rows and index order. Select it through the dialect subtests:

```sh
go test -p 1 -count=1 -v ./model -run '^TestMigrationSchemaStability$/^(sqlite|mysql|postgres)$/^usage_statistics_foundation$'
```

The hosted released probe must also migrate the actual released schema twice.
Record exact SHA/engine evidence; source acceptance is not database compatibility
or retention readiness.

Acceptance evidence must name the actual adverse boundary. In
`TestUsageEventBackfillBatchResumesAfterTransactionalFailure`, require the
source-read interruption and held-read/live-write/late-source-arrival branches on
all three primary engines. A frozen watermark may finish importing its own set
while a later source row stays retained; it does not certify whole-history coverage.
`TestUsageEventBackfillClickHousePreservesPhysicalMultiplicity` requires real
ClickHouse identical physical tuples spanning a batch boundary and preserves all
occurrences through resume and replay. `TestUsageEventRecoveryAfterProcessRestart`
uses two sequential test-binary processes sharing only the disposable fixture
database: one exits with a failed ready obligation, the next recovers it once.
Closing and reopening a connection in one process is not restart evidence.
The actual admin/self list, export and statistics handlers in
`TestLogExportDatabaseMatrix` must show empty retained rows/export counts after
physical deletion while durable totals and historical rates remain identical.
Hosted required-pass manifests include each parent, engine and named branch;
missing or skipped cases fail the gate.

## 7. Wrong vs Correct

Wrong: interpret a successful AutoMigrate or an empty retry page as complete
statistics, then delete logs. Correct: keep source integration, legacy overlap,
reader parity, verified row coverage and cleanup gates separate. Durability starts
after finalized Prepare commits; missing pre-Prepare evidence remains unknown.

## 8. Legacy transition and reader ownership

### Scope / Trigger

Use this contract when exporting live reports into legacy `quota_data`, switching
business readers, importing retained logs or deleting covered numeric logs.
Business statistics never aggregate diagnostic logs. Fact/channel statistics
serve observed source-ready durable contributions before historical activation,
with explicit partial/unknown coverage. The independent legacy dashboard
`quota_data` reader remains available until its disjoint baseline is installed.
Historical activation controls baseline composition and cleanup proof; absence
of its marker must not make already-persisted numeric facts unavailable.
Log summaries isolate cache availability from known quota and raw token counts:
if a matching ready fact lacks cache-read/write or semantic evidence, return
`data.cache_read_tokens = null` and `data.input_tokens = null` while preserving
known `quota`, `rpm`, `tpm` and optional historical rates. Never compute a cache
ratio from an incomplete subset or replace unknown cache fields with zero.

The console does not render recurring current/previous-period coverage banners.
Coverage remains in API responses and controls unknown-value/empty-state handling;
removing those notices never marks a range complete or authorizes log cleanup.
Known values, cache dashes, historical curves and actual load-error/retry UI remain
available across log summaries, dashboards, rankings and channel usage.

### Signatures and schema

```go
ActivateUsageStatisticsLineage(ctx context.Context, lineage UsageReadLineage, expected UsageLegacyQuotaDataBaseline) error
InstallUsageReadLineage(ctx context.Context, lineage UsageReadLineage, proof UsageStatisticsLineageProof) error
```

`UsageStatisticsLineageProof.ExpectedBaseline` is the exact inspected baseline.
Public Install delegates to the production activation proof and rejects replay.
Activate permits an identical already-installed lineage after cleanup, comparing
the complete immutable lineage without requiring deleted source rows to reappear.
Marker-only setup is private to model `_test.go` fixtures and cannot activate a
production installation.

Three additional primary tables record ownership: permanent row 1 in
`usage_statistics_transitions`, immutable event-key acknowledgements in
`usage_legacy_acknowledgements`, and exact hourly baseline ownership in
`usage_legacy_hours`. Migrations preserve existing logs and quota rows, create no
foreign keys and perform no startup backfill.

### Contracts

Tracked legacy export serializes on the transition anchor. Applying the ready
event, incrementing the actual legacy quota row, adding its exact ownership hour
and recording its acknowledgement commit in one primary transaction. Retry keeps
the same occurrence and full payload; anonymous pending buffers block activation.
New source reports use generation 1 for this ownership protocol. Canonical
generation 0 history is ambiguous and prevents activation rather than being
silently dropped or guessed.

Before installing the global reader marker, activation reinspects the baseline
and verifies an imported checkpoint matching namespace, epoch and fence. It
checks every retained consume/refund row is within the checkpoint time/ID extent,
then replays its exact row count, digest and linked ready/applied payloads. An
empty bounded checkpoint cannot hide retained history elsewhere.

The caller must hold an external old-writer, old-buffer, source-mutation and TTL
fence throughout source verification and marker commit. The digest records this
operator prerequisite; the API does not acquire or enforce a distributed fence.
Separate LOG_DB reads are not a cross-database snapshot. No startup or automatic
operation is authorized to manufacture this prerequisite.

Postcutover dashboards combine frozen legacy baseline, live applied hours minus
the exact acknowledgement-owned hours, and the snapshot-consistent ready tail.
Historical log imports do not double-add overlapping dashboard totals. Coverage
remains partial/unknown where historical evidence is unavailable.

A dashboard reader choosing the legacy `quota_data` path materializes every
component, rereads the monotonic lineage marker and retries through the durable
reader if activation occurred. Log-summary and channel readers have no legacy
log-query branch. Channel detail excludes empty-model entries. A missing or
unavailable LOG_DB must not affect an activated business statistics read.

`cmd/usage-statistics` exposes bounded inspect/import/resume and explicit activate
operations. The operator supplies stable source identity, manifest and baseline
proof. After loading the environment, the standalone command sets
`common.IsMasterNode = false` before database initialization. This skips
master-only migrations and ClickHouse TTL synchronization, so opening the source
does not modify or remove the operator-held native TTL configuration. Existing
schemas are a prerequisite. Non-master primary startup checks and durable
prerequisite helpers still run and may write; this is not a read-only connection
mode or permission to perform production cutover. Native TTL and external SQL
deletion remain separate operational controls.

The existing release must deliver this separate executable alongside the server:
both Docker images contain `/usage-statistics`, while binary releases include
matching Linux amd64/arm64, macOS arm64 and Windows amd64 companions in their
checksum manifests. The server entrypoint remains `/new-api`. Invoke the tool
inside the application container, not the PostgreSQL container, so it uses the
intended `SQL_DSN`/`LOG_SQL_DSN` and live source identity configuration. Preserve
that configuration and the external fence for every page/resume/activation call.
Do not print credentials or invent a fence digest as a substitute for the fence.

`docker exec <application-container> /usage-statistics activate -h` is a
no-database argument-help check: current parsing prints `Usage of activate:` and
`flag: help requested`, then exits 1 before environment/database initialization.
Top-level `-h` is not an operation. `inspect-baseline` and `inspect-backfill` are
operator actions with the startup-write caveat above, not harmless help commands.
Use the actual emitted baseline/count/digest and frozen plan fields; there is no
one-command automatic import/activation or automatic deletion on installation.
After proved activation, the ROOT retained-log verification task and guarded
cleanup remain the supported maintenance path; direct SQL deletion bypasses it.

### Validation and error matrix

| Condition | Result |
| --- | --- |
| Missing/mismatched checkpoint or changed baseline | Not ready; no marker |
| Retained numeric row outside imported extent or changed payload | Not ready; no marker |
| Anonymous pending buffer or ambiguous canonical generation 0 | Retain history; no activation |
| Failure during mirror/ack/hour transaction | All related primary writes roll back |
| Public Install called after installation | Reject public replay |
| Same complete lineage replayed through Activate | Idempotent after source cleanup |
| Marker changes while legacy dashboard result is materialized | Discard baseline result and retry durable |
| Fact/channel statistics requested before activation | Observed durable subtotal with partial/unknown coverage, no log query or automatic activation |
| Only cache quantities/semantics are unknown in a log summary | Known quota/RPM/TPM and rates remain available; both cache fields are null |
| Required fact measure/attribution unknown, pending tail truncated, or primary read fails | Error; do not manufacture a successful numeric result |
| Linked log has conflicting present display metadata | Retain row |
| Optional display metadata absent but typed fact exactly matches | Absence alone does not block proof |

### Good / Base / Bad cases

Good: freeze the sources operationally, inspect and import the complete retained
set, verify the baseline and activate under the same fence. Base: before activation
serve independent dashboard data and observed durable fact/channel subtotals,
return incomplete-history metadata, and retain unproved numeric rows. Bad: use a bounded empty
checkpoint as whole-store proof, install a marker directly, or infer exact history
from aggregate subtraction without event ownership.

### Required tests

`TestUsageStatisticsTransitionDatabaseMatrix` exercises the actual emitter,
mirror ownership, same-hour/off-switch/tail behavior and before/after deletion
equality across SQLite/MySQL/PostgreSQL. Its retained-extent and reader-barrier
subtests cover time bounds, ID watermark, payload mutation, dashboard wrappers,
unavailable/nil log connections without attempted serving queries, positive
preactivation statistics, continued cleanup rejection, and empty-model parity.
Require the same matrix under the race detector.
`TestLogStatisticsObservedDurableFactsDatabaseMatrix` must exercise admin/self
summaries and historical rates on SQLite/MySQL/PostgreSQL without seeding a
lineage marker, including ready applied/unapplied facts and cache-input measures.
The existing cache-semantics regression must preserve exact known totals and
verify cache-only unknownness does not reject known quota/raw-token summaries.
The UI must show numeric known cards and a cache dash, including the mobile
details popover, for a successful response containing null cache fields.
`TestUsageStatisticsTransitionRejectsAmbiguousHistoryAndBuffers` protects unsafe
activation states. `TestInstallUsageReadLineageRequiresRetainedSetProof` protects
the exported entry point against missing and incomplete retained-set evidence.
Hosted verification must reject missing, skipped or repeated required passes.
Fresh and actual released-schema migration twice must preserve the three new
tables' rows, columns, indexes and primary keys alongside existing history.

### Wrong vs correct

Wrong: require historical activation merely to display observed durable usage,
or treat an installed marker, successful migration or source-only review as
cleanup readiness. Correct: serve durable subtotals with API coverage metadata and
independently verify the exact integrated SHA on real
engines, retain unresolved rows, and require the operator-held source/TTL fence
and operational rollout prerequisites before production activation or cleanup.

## 9. Historical RPM and TPM

### 1. Scope / Trigger

Selected-range rate charts use durable source-ready consume events in the primary
database. Diagnostic logs never supply chart values. The existing RPM/TPM cards
continue to describe the recent 60 seconds; historical points are bucket averages.

### 2. Signatures

```go
type UsageRatePoint struct {
    Timestamp int64   `json:"timestamp"`
    RPM       float64 `json:"rpm"`
    TPM       float64 `json:"tpm"`
}
type UsageRateSeries struct {
    Rates         []UsageRatePoint `json:"rates"`
    BucketSeconds int64            `json:"bucket_seconds"`
}
ReadUsageEventRates(ctx context.Context, filter LogFilter) (UsageRateSeries, error)
```

`GET /api/log/stat` and `GET /api/log/self/stat` accept optional
`include_rates=true`. Successful opt-in responses add `data.rates` and
`data.bucket_seconds`; the existing top-level `coverage` and recent `data.rpm`
and `data.tpm` retain their meanings. No new environment variable is required.

### 3. Contracts

Opt-in requires explicit positive Unix-second `start_timestamp` and
`end_timestamp`, inclusive, with end at least start. For duration `end-start+1`,
the nominal bucket width is `60 * max(1, ceil(duration / (1440 * 60)))` seconds.
Buckets start at the requested start, not a rounded wall-clock minute. Return at
most 1,440 ordered dense points. Normalize the last point by its actual selected
duration, which may be shorter than the nominal width.

RPM is consume count times 60 divided by bucket duration. TPM uses raw prompt
plus completion tokens, checked before conversion to a display float. One grouped
primary query includes each ready fact once regardless of whether its projection
was applied. Pending, unknown-outcome and refund events do not count as consumes.
SQL modulo computes start-relative offsets consistently across the three engines.
Use the same authenticated scope, filters and known-mask requirements as the other
fact readers. The HTTP handlers and low-level subtotal readers remain available
before historical activation when their required numeric facts are known.
Coverage alone is not an activation gate. Dense zero points are subtotals under
the accompanying coverage, never proof that historical capture was complete.

The frontend requests rates for its selected range, carries scope through query
identity and cancellation, and renders server-provided values. It must not derive
historical curves from log rows or repeat the recent card value in every bucket.

### 4. Validation & Error Matrix

| Condition | Result |
| --- | --- |
| `include_rates` omitted or exactly `false` | Existing stat response, no historical fields |
| Repeated or non-boolean `include_rates` | Existing `Invalid parameters` error |
| True with missing/repeated/non-positive/malformed bounds or reversed interval | `Invalid parameters` before statistics reads |
| Ordinary self request exceeds its allowed time range | Existing self-range policy still applies |
| Unknown required attribution or token facts | Not ready; do not invent zero |
| Primary query failure or checked aggregate overflow | Error; no successful partial response |
| No observed consumes in a valid ready interval | Dense zero subtotal with coverage |

### 5. Good / Base / Bad Cases

Good: `[1001,1061]` yields a 60-second bucket at 1001 and a one-second bucket at
1061; one consume in the latter has RPM 60. Base: a complete selected minute with
two consumes and 300 raw tokens has RPM 2 and TPM 300. Bad: divide the final
one-second bucket by 60, add applied projections to their source facts, or label
zero bins as complete history.

### 6. Tests Required

`TestUsageEventRateSeriesDatabaseMatrix` must pass on real SQLite, MySQL and
PostgreSQL. Assert exact start anchoring, inclusive ends, shortened final bins,
the 24-hour width threshold, all/self/others and dimension filters, ready versus
pending/refund facts, unknown dimensions/tokens, aggregate overflow and MaxInt64
bounds. Applying events repeatedly and deleting diagnostic rows must leave points
unchanged. Keep `TestLogUserScopesShareListStatAndStream` expectations backed by
independent facts. Existing controller API tests must verify opt-in shape, strict
invalid options, authenticated self binding and error envelopes. The existing
usage-log statistics UI suite covers scope/range replacement, cancellation,
failure/retry, coverage and server-provided points. Hosted evidence is required;
authored tests alone do not establish a pass.

### 7. Wrong vs Correct

Wrong: aggregate retained logs or hourly projections to guess minute curves, then
fill unknown historical periods as verified zero. Correct: aggregate durable
ready event seconds once, normalize each selected bucket's actual duration and
retain API coverage and the chart's unknown-value and readiness handling.

## 10. Retained-log verification task

### 1. Scope / Trigger

The maintenance UI answers whether the numeric consume/refund rows observed in
the current log database have matching durable evidence. This read-only check
never imports, activates, deletes logs, changes TTL or authorizes SQL truncation.

### 2. Signatures

`POST /api/system/tasks/usage-statistics-verify` is root-session-only and no-store.
Optional positive integer `target_timestamp` is exclusive; omission selects all
retained numeric rows. Existing system-task current/detail APIs expose task type
`usage_statistics_verify` and its progress/result.

`UpdateSystemTaskStateWithContext`, `FinishSystemTaskWithContext` and
`ReleaseSystemTaskLockWithContext` accept the caller context; legacy wrappers
retain their existing signatures and behavior for unrelated handlers.

### 3. Contracts

`VerifyRetainedUsageLogs(ctx, target, progress)` uses pages of at most 100 and the
existing exact deletion-proof verifier. Result fields include `source_kind`,
`observed_at`, nullable `target_timestamp`/`min_timestamp`/`max_timestamp`,
`total`, `checked`, `verified`, `blocked`, `progress`, `scan_complete`,
`snapshot_verified`, `source_changed`, `cleanup_supported`,
`activation_installed`, `reason_code` and `full_history_coverage`.

Do not conflate physical retained-row counts with usage totals or complete
historical coverage. Start/end extent comparisons detect some source changes,
but not all same-count/time-range mutations. The result describes an observed
set, not a distributed freeze or reusable cleanup token. Application cleanup
must still verify its exact rows; activation keeps its operator-held source,
old-writer/buffer and TTL fence prerequisites.

Retain the last completed task ID when current-task polling returns null. After
an uncertain POST, discover an existing task; a null discovery is still
unconfirmed and cannot silently initiate another verification.

Verification progress uses the running context for both UPDATE and MySQL
unchanged-row lease confirmation COUNT. Terminal progress, result and release
share one five-second `context.WithoutCancel` cleanup context. Cancellation may
record failure but never bypass running-status, owner or unexpired-lease guards.
Never leave the progress COUNT unbounded or create a fresh deadline per terminal
write; both would escape the intended cancellation or cleanup budget.

### 4. Validation & Error Matrix

| Condition | Result |
| --- | --- |
| Missing historical lineage | `lineage_not_installed`; no imports or marker writes |
| A retained row lacks exact durable proof | `row_proof_blocked`; no delete permission |
| Observed extent changes | `source_changed`; explicit new verification required |
| ClickHouse source | Metadata plus `clickhouse_cleanup_unsupported`; never verified cleanup |
| Query/cancellation/progress-persistence error | Failure or unconfirmed result; never successful empty proof |
| Repeated/malformed/non-positive cutoff | Invalid parameters before task enqueue |

### 5. Good / Base / Bad Cases

Good: all observed numeric rows have exact independent facts and the UI reports
the snapshot time/range/counts. Base: no lineage explains why the check cannot
confirm readiness. Bad: interpret a green result as permission to truncate the
database or assert that unavailable historical logs were imported.

### 6. Tests Required

`TestRetainedUsageLogVerificationDatabaseMatrix` runs on real SQLite/MySQL/PostgreSQL;
`TestRetainedUsageLogVerificationClickHouseMetadata` runs against actual ClickHouse.
`TestSystemTaskUsageStatisticsVerificationProgressAndHistory` covers scheduling,
progress/history, UPDATE/COUNT cancellation and lost-lease failure handling with
deterministic barriers. The real-router session test covers root,
admin/user/PAT denials and repeated task reuse. Existing maintenance UI tests
cover completed-result retention, uncertain POST discovery, retry and no mutation.

### 7. Wrong vs Correct

Wrong: remove warnings by claiming every retained row is safe without checking it.
Correct: show the exact observed proof and keep guarded cleanup authoritative.

## 11. Site dashboard summary

### 1. Scope / Trigger

Overview compares personal usage with site aggregates. This read-only endpoint
uses the same dashboard lineage and disjoint baseline, applied hours and ready
tail as the personal reader. It never sums users' current balances or removable
diagnostic logs and does not change billing, cleanup or activation behavior.

### 2. Signatures

`GET /api/data/site-summary?start_timestamp=<seconds>&end_timestamp=<seconds>`
uses `UserAuth`, the handler's current Admin/Root role gate and PAT `log:read`.
The model entry point is
`GetSiteUsageSummary(ctx context.Context, start, end int64) (SiteUsageSummary, error)`.
No schema migration or environment setting is introduced.

### 3. Contracts

The ordinary success envelope contains `data.generated_at`, `start_timestamp`,
`end_timestamp`, `last_24h`, `historical`, `trend`, `recent_coverage` and
`historical_coverage`. Timestamps use Unix seconds. Both totals objects contain
`quota`, `token_used` and `count`; trend is the existing hourly `QuotaData` shape
aggregated only by `created_at`, with no user, channel or model attribution.

Preserve the exact requested window, including the personal dashboard's existing
`end = now + 3600` convention. Do not clamp the end to the current second.
`last_24h` describes the supplied window, at most 24 hours; historical is the
dashboard range from zero through the supplied end. Coverage travels with both
views. An unverified empty range is not proof of zero, and the frontend must not
manufacture its share or comparison curve. Checked arithmetic rejects overflow.

The handler holds one process-local successful snapshot for 60 seconds, keyed by
primary database handle and exact start/end. Its mutex coalesces misses, and a
different range replaces the single entry. Role, range and request-context
checks occur before lookup. Authorization failures, invalid ranges and database
errors never populate the cache. A cached snapshot retains its `generated_at`.

### 4. Validation & Error Matrix

| Condition | Result |
| --- | --- |
| No valid dashboard credential | Authentication middleware rejects the request |
| Ordinary user, including a warmed-cache request | HTTP 403; no site data |
| PAT without `log:read` | Scope middleware denies access before the handler |
| Missing, malformed or non-positive start/end | Existing parameter error envelope |
| End before start or span greater than 86400 seconds | `invalid time range` |
| Authorized identical range within 60 seconds | Same successful snapshot and generation time |
| Expired/mismatched cache and primary read failure | Error; no stale success or invented zero |
| Incomplete historical coverage | Observed values plus explicit coverage metadata |

### 5. Good / Base / Bad Cases

Good: one applied event and one ready-tail event each contribute once, alongside
the separate historical baseline. Base: a fresh unverified empty database returns
coverage that keeps comparison curves and shares absent. Bad: shrink only the
site window, reuse an authorization result from the cache, or infer lifetime
consumption from account balances.

### 6. Tests Required

`controller/usedata_flow_test.go` covers role denial, exact totals/window,
successful cache reuse, expiry and database-error propagation.
`TestGetSiteUsageSummaryDatabaseMatrix` requires actual SQLite, MySQL and
PostgreSQL, exact baseline/applied/tail totals and operation with `LOG_DB = nil`;
record engine versions from its logs. Existing real-router scope tests cover
anonymous/session/PAT authorization. Overview unit and Playwright tests must
compare self/site windows, trusted zero versus unverified empty coverage,
1440/375 light/dark curves and long comparison labels without clipping.

### 7. Wrong vs Correct

Wrong: treat an HTTP 200 or an empty chart as verified zero, or put a role check
only on cache misses. Correct: preserve coverage and exact time bounds, authorize
every read, and cache only successful site aggregates.
