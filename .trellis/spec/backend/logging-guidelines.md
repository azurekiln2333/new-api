# Logging Guidelines

## Deduplicated raw request publication and reads

### 1. Scope / Trigger

Applies to the asynchronous raw-session store in `model/log_request_blob.go`,
its database fixtures, and the shared raw viewer. Legacy redacted detail
projection remains a separate fallback; a raw dropped marker does not erase it.

### 2. Signatures

- `FlushLogRequestRawWriter(ctx context.Context) error` waits for accepted raw
  writes and dropped markers without shutting down either worker.
- `ShutdownLogRequestRawWriter(ctx context.Context) error` permanently closes
  the process writer and belongs to application shutdown, never per-test cleanup.
- `WriteLogRequestRaw(ctx, ref, writer)` reconstructs exact ordered original bytes.
- `common.RequestContentRawSnapshot(c)` returns capture metadata and a detached
  Raw descriptor/Segments without copying the legacy Payload; Source retains
  the same single-use ownership gate. `RequestContent(c)` keeps its full-copy
  contract for callers that need the projection.
- `GET /api/log/session/:session_id` returns ApiSuccess `{success,message,data}`;
  data contains `turns`, opaque `next_cursor`, `has_more`, and `context.turns`.
- `GET /api/log/request/:ref/raw` returns octet-stream bytes with Content-Length,
  X-Content-SHA256 and no-store, without a JSON envelope.

### 3. Contracts

Raw and drop enqueue register pending work under the same mutex as acceptance.
Pending covers dequeue, source reads, publication, error/panic drop handling,
lease Close and final database work. A database fixture stops issuing requests,
flushes successfully, then restores globals and closes handles. Queue length,
charged bytes, a visible manifest or a deleted durable marker alone cannot join
the entire worker. Flush leaves future captures enabled.

Write probes use bounded metadata batches inside the existing writer gate.
Dedup hits still verify every original segment and the complete body digest;
whole-body fallback retains segment validation and rejects trailing source bytes.
Distinct misses encode once, and insert batches respect both row and encoded-byte
budgets. ClickHouse physical duplicates require consistent raw lengths; stale
duplicate rows must also receive lazy timestamp refresh before ordinary GC.
Hot/repeated source spans share a request-local buffer of at most 64KiB. Hash
the original bytes before discarding them; buffering never exempts a segment,
complete-body digest or trailing EOF check. Publication metadata reads must not
materialize the unused legacy Payload.

Read windows bound distinct hashes and decoded bytes, preserving manifest order,
full output size and SHA. Enforce actual encoded byte length in the database
before materialization: SQLite uses `LENGTH(CAST(payload AS BLOB))`, PostgreSQL
uses `OCTET_LENGTH(payload)`, and MySQL/ClickHouse use their byte-length functions.
SQLite TEXT length stops at NUL and is not a byte bound. Bound decompression
output during decoding, not only after allocation. ClickHouse grouped duplicate
reads must avoid aggregate aliases replacing source columns in SELECT, WHERE
or HAVING; qualify every input column or use distinct result aliases.
One reconstruction owns its lazy capped decoder. Window scratch may be reused
only after its users finish; decoded chunks remain independent until their
ordered writes complete. Keep streaming raw reads free of an extra full-body DTO.
Manifest metadata decoding starts with a small growable destination, not a fixed
1MiB reservation. Initial capacity is not an output limit: retain historical
large fields, the explicit decoded-size checks and fixed storage errors.

Canonical hashes preserve standard JSON Marshal output and UseNumber lexemes.
A typed fast path is limited to exactly two distinct literal role/content keys
with string values; canonical data uses full strings, never bounded role
metadata. Duplicate, escaped or unknown keys and other value types retain the
generic path. Exact object/array spans may reuse one scan-local Decoder only
after verifying an empty Buffered reader and fully consumed input; do not issue
an extra Decode to EOF that poisons the next span.

Session consumers must use `turn_seq` as the session-local unique order/key and
`session_id` plus `turn_seq` across sessions; `turn` is compatibility data. Fetch
original bytes using the returned `ref`. Messages/Tree/Raw are the required
viewer contract; the verified 0ddb frontend still uses the legacy detail
projection and has no session API wiring or real-session browser E2E evidence.
Session and raw reads retain AdminAuth, LogRead and PAT log:read authorization.
Message entries contain role/hash/bytes metadata, not message bodies; findings
currently has no entries. JSON-stringifying the old projection is not raw bytes.

Raw-only snapshot access neither reads nor takes/releases Source. It detaches
Raw and Segments, preserves nil/empty shape and ingress metadata, and shares the
single Take gate across every snapshot. Finish enqueues before closing its
request writer; request cleanup closes an untaken source, while an accepted
worker owns its taken reader through publication/drop and Close.

### 4. Validation & Error Matrix

| Condition | Required result |
| --- | --- |
| Flush has pending work and context expires | Context error; keep worker operational |
| Raw job has closed its body but drop/final SQL remains | Flush continues waiting |
| Source changed, segment hash invalid, truncated or extra bytes | No raw publication; retain recovery evidence |
| Encoded row exceeds its byte bound, including NUL/Unicode payload | Reject before materializing payload |
| Missing/conflicting chunk, invalid codec, size or digest | Fixed storage failure; no successful partial body |
| Raw capture is dropped | Session reports dropped; legacy projection/status/accounting remain intact |
| Raw-only snapshot is read or mutated | No source I/O or ownership transfer; stored descriptor/segments unchanged |
| Request cleanup follows a successful Source.Take | Taken reader remains readable; its owner closes it exactly once |

### 5. Good / Base / Bad Cases

Good: repeated history verifies original bytes, skips hit compression and reads
chunks in bounded windows. Base: legacy details remain readable after raw drop.
Bad: restore a fixture DB immediately after a handler enqueues, or use text
character length as a prefetch memory limit.

### 6. Tests Required

Extend `TestRequestSessionRetryReusesAllocatedTurn/bounded_raw_writes`,
`TestRequestRawManifestRoundTripDatabaseMatrix`,
`TestRequestContentReadWindowsAndFailures` and `TestFlushLogRequestRawWriter`.
Assert exact bytes/SHA, ordered repeated hashes, query/write budgets, failed
publication rollback, prefetch rejection, pending lease/drop completion and
capture after Flush. Run the actual SQLite/MySQL/PostgreSQL, independent log,
ClickHouse and minimum-version matrices; run router cleanup under the existing
race selector. Keep the identical durable baseline/candidate benchmark fixture
and report actual time, allocation and byte results separately from CI success.
`TestRequestContentRawSnapshotMetadataAndIsolation`,
`TestRequestContentRawSnapshotDoesNotClonePayload`,
`TestRequestContentRawSnapshotAbsentAndMetadataOnly` and
`TestRequestContentRawSnapshotSourceLifetime` cover metadata/shape, absent and
internal-review guards, projection-independent allocations and real memory/file
lease lifetime. Keep baseline/candidate fixture hashes identical. Original
five-sample medians and separate instrumented CPU/alloc_space runs serve distinct
purposes: diagnostic process totals include setup and differing iteration counts,
so total allocated MB cannot replace per-operation B/op. A repeated fixed body
measures aggregate hot steady state, not an independent cold-write series.
Benchmark execution success and a ratio below 4x do not establish the CPU goal.
`TestRequestContentManifestDecompressionBounds` preserves tiny metadata memory,
large historical output, empty non-nil output and failure semantics. Full
`msgscan` tests cover canonical identity, typed equivalence, sequential buffer
reuse, invalid-input draining and exact memory/disk bytes; a focused sequence
test alone does not establish the complete canonical equivalence table.

### 7. Wrong vs Correct

Wrong: `len(queue)==0` followed by restoring `model.DB`. Correct: stop producers
and successfully Flush accepted work through all worker cleanup before restoring
the database. Wrong: use SQLite `LENGTH(payload)` to cap bytes. Correct: measure
the BLOB byte length before fetching the payload.

## Original relay request diagnostics

### 1. Scope / Trigger

Apply this contract to authenticated inference capture, consume/error/refund log
writing, asynchronous task provenance, administrator detail reads and retention.
It does not authorize request bodies in audit events or process logs.

### 2. Signatures

- `common.BeginRequestContentCapture(c) bool` installs one authenticated POST
  owner before protocol preparation or plugins. `common.RequestContent(c)`
  returns detached original text independent of `BodyStorage` replacement.
- `model.WithLogRequestDetail(ctx, snapshot, writeLog)` links a log with bounded
  diagnostics. `model.InsertTaskWithRequestContent(ctx, task, snapshot, ...)`
  must insert the authoritative accepted task exactly once.
- `GET /api/log/request/:ref` uses `DisableCache()` before `AdminAuth()` plus the
  existing PAT `log:read` rule. Success data is
  `{ref,request_id,submit_node_name,status,captured_bytes,truncated,payload}`;
  `payload` is an object, not a JSON-encoded string.
- Payload rows live only in `LOG_DB.log_request_details`. Primary
  `DB.log_request_content_protections` and `TaskPrivateData.RequestContent` hold
  references and coordination metadata, never payload bytes.
- `LogRequestPayload.Value() (driver.Value, error)` exposes native string bytes
  to database drivers; `(*LogRequestPayload).Scan(any) error` accepts strings,
  byte slices and SQL NULL. Keep the dialect-specific text column definition.
  ClickHouse's named-value path does not perform the default `database/sql`
  conversion of an arbitrary named string.

### 3. Contracts

- Capture only `messages`, `prompt`, `input`, `instructions`, `system`, `contents`
  and `systemInstruction`, including whitelisted multipart text fields. Keep
  roles/text structure; omit credentials, file bytes and signed media URLs.
- Capture defaults to enabled with a 262144-byte limit. Persisted
  `log_setting.request_content_enabled` / `request_content_max_bytes` supply
  cluster defaults; explicitly set `REQUEST_CONTENT_LOG_ENABLED` /
  `REQUEST_CONTENT_LOG_MAX_BYTES` override them on each node. Bounds remain
  256–134217728 bytes and the server body limit. The byte budget includes escaped
  JSON overhead. Truncation leaves valid UTF-8 and JSON; rejected unread bodies
  remain unread.
- `RequestContentSnapshot.Payload` has `json:"-"`. Only the authorized detail DTO
  serializes it. Ordinary logs, lists/exports, consume parameters and process
  logs must not carry this payload.
- `other.admin_info.node_name` is the instance executing that log operation.
  `submit_node_name` is frozen ingress provenance. A US settlement does not
  inherit HK as its processing node; historical task nodes are submission-only.
- A body read requires an exact surviving consume/error/refund link matching
  ref, server request ID and user. A random ref or displayed list ID is not
  authorization. Self/token projections omit `admin_info`.
- Same-store detail/link operations share one transaction. Supported configured
  SQLite `local` aliases resolve to `SQLitePath` and reuse the primary handle in
  `InitLogDB`; a second pool cannot write that file while its writer lock is held.
- Independent stores commit `write_pending`, then `link_pending` before a remote
  log insert. Holder/generation checks and exact `link_id` fence unknown outcomes.
  An older retry's surviving ref does not prove the pending insert committed.
  Pending deletes and retired refs cannot be reused; late bytes are swept.
- Cleanup checks renewable ingress leases, surviving logs and durable task
  liveness, including terminal `BudgetPending` and unresolved refunds, using the
  primary transaction. Storage errors never mean no references.
- `log_setting.retention_days` defaults to 0 (keep forever). An absent
  `log_setting.request_content_retention_days` defaults to 3 days; explicitly
  persisted 0 remains keep-forever, and positive overrides remain unchanged.
  Both retain whole-day bounds 0–36500. Master-only scheduled usage cleanup selects bounded
  relational ID pages; content expiry preserves usage rows and active task/writer
  protections. `expire_pending` / `retired` fences reject reads and delayed writes
  even while an old usage link survives. Never treat age alone as permission to
  remove an uncertain pending operation.
- `model.ExpireLogRequestDetails(ctx, cutoff, limit)` uses an exclusive creation
  cutoff and existing cross-store fencing. `GET /api/option/log_storage` is
  root-only plus PAT `option:read`, with `no-store`; response data includes
  `tables[{name,database,bytes,estimated}]`, effective `capture_enabled` /
  `capture_max_bytes` and their override booleans. Unavailable bytes are null,
  never fabricated zero; SQLite must not scan payloads for per-table sizes.
  PostgreSQL deletion only makes space reusable; VACUUM FULL / pg_repack is a
  separate authorized operational action, never automatic application cleanup.
- Stored request payloads may use `newapi-request-content:gzip:v1:` followed by
  base64 of a gzip BestSpeed stream. `REQUEST_CONTENT_LOG_COMPRESSION_ENABLED`
  defaults to true and controls new encoding only. Try payloads at least 4096
  bytes and keep the encoded form only when the complete marker/base64 value
  saves at least one eighth of the original bytes. `captured_bytes`, truncation
  and immutable request snapshots always describe the original JSON.
- Decode only in `GetLogRequestDetail` after the surviving-link, user/request
  identity and protection/tombstone checks. Reading is independent of the write
  flag and today's capture limit. Enforce the historical 128 MiB bound, strict
  base64, one gzip member, at most captured_bytes+1 decoded bytes, exact original
  length, checksum/end-of-stream/no trailing data and a valid JSON object.
  Legacy plain JSON and historical captured_bytes=0 remain readable. Corruption
  returns the fixed value-free storage error through the existing empty404;
  never expose the encoded envelope, partial body or raw codec error.
- Compression rollout requires all readers to support the decoder. Set the
  compression flag false on initial upgraded nodes during a rolling upgrade,
  then enable after all readers are compatible. An older binary cannot read
  compressed rows; false does not convert them. Roll back only to a compatible
  decoder build unless a separately authorized conversion/restore is performed.
  PostgreSQL TOAST and ClickHouse already have engine compression: application
  byte savings are not evidence of a specific physical-disk saving.

### 4. Validation & Error Matrix

| Condition | Required result |
| --- | --- |
| Anonymous/model token/common user/PAT without scope | Existing authentication/authorization denial; no body; `no-store` |
| Malformed, unknown, unlinked or cleaned reference | Empty 404, even before physical cleanup |
| Detail preparation fails before log/task callback | Business insert still runs; persisted metadata is `storage_failed` |
| Accepted task insertion or commit was attempted and fails | Return its error; never attempt a second authoritative insert |
| Final API error has `ErrOptionWithNoRecordErrorLog` | Mark `request_error_log_excluded` at the final boundary; fallback cannot recreate it |
| Independent remote insert/delete has uncertain outcome | Keep pending/retired fencing; lease expiry alone is not proof of rollback |
| Metadata-only later caller finds no original detail | Do not synthesize an empty recorded body |
| Retention days outside 0–36500, fractional days, non-boolean capture or bytes outside 256–134217728 | Reject single/batch settings before persistence/publication |
| Expired/retired content with a surviving usage link or delayed remote bytes | Empty 404; keep the value-free tombstone and reclaim late bytes safely |
| Storage metadata unavailable or not cheaply supported | Return null bytes; no payload/count scan and no invented empty table |
| Absent content retention / explicit stored 0 | Use 3 days / preserve keep-forever respectively |
| Corrupt, oversized, unknown-version or multi-member compressed payload | Fixed value-free storage failure; no envelope or partial JSON response |
| Compression flag becomes false after encoded history exists | New writes stay plain; existing encoded history still reads correctly |

### 5. Good / Base / Bad Cases

- Good: retry error and later success share one immutable snapshot; deleting one
  retry preserves the success-linked body. HK submission and US refund retain
  distinct submission/processing nodes.
- Base: old logs remain readable summaries without invented content or nodes;
  explicit zero retention leaves their history untouched.
- Good: the absent content setting uses three days; unpinned payloads
  expire independently while logs remain and active tasks retain their payload.
- Bad: serialize a snapshot into consume parameters, fetch by display ID, overwrite
  an explicit zero on upgrade, or expire an uncertain fence merely because time passed.

### 6. Tests Required

- `TestRequestContentCapture.*`: memory/file storage, actual replacement,
  escaped UTF-8 byte budget, nested secrets/media, multipart and status states.
- `TestLogRequestDetailStorageDatabaseMatrix`: real SQLite/MySQL/PostgreSQL,
  shared/independent stores, fresh/unchanged released-log schema, migration twice,
  >64 KiB payload, surviving retries, task liveness, cleanup during publication.
  Missing DSNs explicitly skip; configured connection failures must fail.
- `TestLogRequestPayloadIsAStringDriverValue`: the installed ClickHouse String
  converter must accept the actual payload type and preserve its bytes. This
  local driver regression complements the real server storage matrix.
- `TestLogRequestDetailPayloadCodec`: beneficial compression, tiny/incompressible
  fallback, flag-independent decode and all bounded corruption failures.
  The real storage matrix also inspects the raw stored column and reads both
  legacy/new history after lowering today's capture cap. Driver coverage includes
  an actual compressed string. Test byte ratios are fixture-only observations.
- `TestUpdateOptionPersistsAcrossDialects`: absent content retention is3; persist0,
  reset the live field to3, then reload0 from actual SQLite/MySQL/PostgreSQL.
- `TestLogRequestDetailConfiguredSQLiteAlias`: actual configured
  `SQL_DSN=local` / `LOG_SQL_DSN=local` startup and persisted payload/link.
- `TestLogRequestDetailIndependentStoreRecovery` and
  `TestLogRequestDetailWriterLeaseAndTaskFallback`: exact late links, lost delete
  acknowledgement after actual SQL, retired late writes, lease release and task
  fallback without duplicate authoritative insertion.
- `TestLogRequestContentAuthorizationAndLinks`,
  `TestRequestContentRelayLogLifecycle` and
  `TestResponsesWSRequestRunnerRequestContentDiagnostics`: server permissions,
  no-store on denials, associations, original prompts, node provenance, per-turn
  snapshots and final no-record exclusions.
- `TestLogRequestDetailRetentionDatabaseMatrix`: actual relational/ClickHouse
  stores, repeated migration and legacy preservation, exclusive cutoff,
  writer/task/pending protection, surviving log, delayed-write tombstone,
  idempotency, bounded repeated relational deletion and honest metadata.
- `TestRequestContentCapturePersistedSettingsAndEnvironment`,
  `TestSystemTaskLogRetention` and `TestPersonalAccessTokenLogStorageScope`:
  explicit environment precedence, keep-forever/follower-off scheduling,
  disable-at-next-batch and root/scope denial. Scheduler fixture is SQLite-only;
  it is not a replacement for the real storage matrix.
- These are required assertion points, not passing-results claims. Run the
  current workflow on the final integrated SHA; source-authored or skipped
  fixtures do not establish compatibility.
- Run `go test -race -p 1 -count=1 ./model -run '^TestLogRequestDetail'` with real
  relational DSNs. ClickHouse requires actual `TEST_CLICKHOUSE_DSN` execution;
  a skip or relational pass does not verify native TTL, duplicate/nontransactional
  writes or synchronous mutations.

### 7. Wrong vs Correct

Wrong: hold a SQLite primary writer transaction, then insert the body through
another pool to that file; or clear `link_pending` because any retry shares its ref.

Correct: reuse the same-store transaction/handle; for independent stores retain
operation identity and require its exact link before releasing the fence.

Wrong: enable compressed writes while an old reader is still serving, or use
today's smaller capture cap to reject valid historical data.

Correct: stage all-reader decoding first and keep a fixed historical read bound;
toggle new writes independently from decoding and from retention.

Wrong: weaken production activation/storage checks to repair a fresh fixture.

Correct: seed required `Option`/allocation schema before follower `InitDB`, use
isolated external databases for fixed-name allocation tables, and close fixture
handles in cleanup. Keep the production fail-closed check unchanged.

Relay/adaptor tests without their own database use
`internal/testutil.UseInactiveChannelBudget(t)`. It creates a temporary SQLite
`Option` table with no durable activation marker, sets
`CHANNEL_BUDGET_ENABLED=false`, and restores both database handles and dialects
in cleanup. Tests that already own a database add `Option` to that fixture
instead. A false process flag alone cannot replace the activation read. Do not
set `IsChannelTest` or change runtime admission to make these fixtures pass.

## Compact request-error monitoring and safe outbound errors

### 1. Scope / Trigger

Use this contract for R29 operational error groups and R34 client error delivery.
Numeric usage remains in the durable statistics stores. Compact occurrences are
independent of retained diagnostic rows and do not duplicate bodies or prose.

### 2. Signatures

- `service.CaptureRequestErrorMonitor(c, channelID, apiErr, info) error` runs at
  `RecordRelayErrorLog`'s existing enabled/no-record boundary.
- `GET /api/log/errors` and `GET /api/log/errors/:fingerprint` require an admin
  browser session, live `authz.LogRead` and `no-store`; PATs are denied.
- Primary tables: `request_error_monitor_occurrences` and permanent
  `request_error_monitor_states`, singleton `id=1`. Startup initializes its
  `coverage_started_at` once and preserves counters on subsequent migrations.
- `PrepareSafeClientError` returns an outbound copy; `SanitizeUpstreamErrorEvent`
  projects provider error envelopes at actual HTTP/SSE/WebSocket/plugin sinks.

### 3. Contracts

The compact store retains at most 50,000 rows for seven days. Writers serialize
through the durable singleton, deduplicate correlation/channel/retry/attempt/phase
and use bounded expiry/capacity deletion. Capture has a two-second deadline;
queries have five seconds. The scheduled master cleanup uses at most 101 batches
of 500 rows within one minute. Capture failure logs only a fixed value-free warning
and cannot replace the original client, retry, health, accounting or log outcome.

Group filters are `page`, `page_size`, `category`, `status_code`, `channel_id`,
`model_name`, `start_timestamp`, `end_timestamp`. Pages are at most 100 groups;
samples and per-group dimensions are at most 20. Only safe fixed categories/codes,
server correlation and an exact saved-catalog model may be retained. Never retain
raw errors, tokens, IPs, URLs, request/response bodies or user identity in this store.

One filtered SQL aggregate collapses `(fingerprint, channel_id, model_name)` with
binary model spelling, count, earliest/latest timestamp and `MIN(id)`. Stream
tuples ordered by `MIN(id)` and fold exact counts/timestamps into fingerprint
summaries, retaining the first 20 distinct values per dimension. The physical
50,000-row limit bounds tuples and summaries; never materialize raw occurrences.
Derive the exact group total from these summaries, sort by latest timestamp
descending then fingerprint ascending, and select the requested page. Empty or
out-of-range pages still report the exact total. Avoid separate full-source
count, page and dimension aggregation passes within the shared five-second limit.

The canonical fingerprint already includes category, status, code, protocol and
phase. Fetch canonical labels for at most 100 minimum-ID representatives from
the selected page in the same singleton transaction; verify each representative
still matches its group. Do not aggregate repeated text labels across every
occurrence. Preserve the context through cursor iteration, scan, close, sorting
and label lookup; a partial read never produces successful data. Keep exact
totals, timestamps, deterministic ordering and the full-capacity regression.
A source optimization does not prove the fixed read deadline until the hosted
race matrix passes. Internal phase-context errors preserve `%w` cancellation
identity; the API still returns its fixed failure message without query details.

Safe client projection follows provider provenance independently of retry/health
classification. Provider-controlled policy-looking codes cannot exempt an error
from projection. At a native Chat writer, detect populated errors independently
of optional root `type` decoding; a non-string extension must not permit raw error
bytes to pass through. Sanitize converted Responses failures at the actual event
writer, after internal usage and stream state have been observed. Populated
HTTP-200 error objects remain errors when optional type is absent; empty objects
retain their existing inert behavior.
Native Chat envelope decode failures must return before raw output, even when
the scanner records them as soft errors. Ordinary successful frames with empty
error objects stay unchanged; an explicit error event type still requests safe
projection. Exercise both buffered-final and before-next-chunk writer paths.

Image and audio/TTS SSE writers must use the same safe envelope projection after
observing original usage/error data. Recognize the image handler's root
`upstream_error` alias, including its existing trimmed/case-insensitive spelling,
without changing the emitted event type. Malformed envelopes stop before raw
output. An unmarked empty `error: {}` remains inert; populated unknown error
objects and explicitly marked error events still require projection.

Public consume-log `stream_status.errors` and `end_error` are also presentation
sinks. Generate detached safe strings using request correlation; never serialize
untrusted retained provider prose merely because it came from internal stream
tracking. Preserve original `StreamStatus` evidence, outcome, error count and
usage. Typed local diagnostics retain their existing safe projection behavior;
text-only stored error entries have no trustworthy provenance exemption.

Violation-fee normalization must retain original causes, top-level metadata and
explicit no-record policy while applying the existing normalized fee code and
skip-retry rule. Do not reconstruct an already-prefixed error through a public
DTO and silently restore default recording. The marker branch still assigns the
existing normalized internal code/type; repeated normalization must not append
metadata again. Charge decisions continue to use that internal error. Only the
persisted public `upstream_error_type` / `upstream_error_code` are derived from
`PrepareSafeClientError`, since a provider can supply a chargeable fee code with
an arbitrary secret-bearing type. No fee arithmetic or eligibility changes.

Metadata exposes capture/retention/capacity, truncation counters and observation
time. `incomplete=true` and `capture_continuity_verified=false` reflect optional
capture; migration or a populated page does not prove continuous history.
The page scopes caches by account/session/role/live permission, consumes query
AbortSignals and synchronously masks stale identities. A retained-log action
uses real authorized rows with matching request ID/type/channel; `mon-` IDs have
no fabricated log link. The old log API remains role-based and otherwise unchanged.

### 4. Validation & Error Matrix

| Condition | Result |
| --- | --- |
| Ordinary/anonymous/PAT session or revoked `log.read` | Denied before monitor evidence |
| Invalid or repeated filter / malformed fingerprint | Fixed invalid-parameters response |
| Missing/unavailable primary store | Retryable failure; never successful empty data |
| Capture disabled or error excluded | No compact occurrence and no fallback capture |
| Compact capture fails for an otherwise eligible error | Diagnostic/error policy continues unchanged |
| Provider promotional prose or secret-bearing error envelope | Fixed localized outbound category and correlation |
| Diagnostic row deleted or not retained | Compact evidence remains; no invented detail row |

### 5. Good / Base / Bad Cases

Good: a retry's original error still drives health while its outward error and
stored detail omit provider promotion. Base: unknown classification remains a
fixed unknown category. Bad: mutate the original error before retry decisions,
archive arbitrary provider code text, or fabricate a diagnostic ID from a sample.

### 6. Tests Required

`TestRequestErrorMonitorDatabaseMatrix` covers real SQLite/MySQL/PostgreSQL,
deduplication, cancellation, filtering, rollback and bounded eviction.
It also asserts first-observed capped dimensions, case-distinct model names,
exact capacity totals and cancellation after cursor acquisition.
`TestRelayErrorMonitorCapturePreservesDiagnosticOutcome` exercises the real log
caller for eligible/excluded/off/failing capture and log-independent retention.
`TestMonitoringAndUsageVerificationRequireAuthorizedSessions` plus dashboard route
inventory tests cover the real route stack. Existing safe-error HTTP/SSE/WS/plugin
suites must retain exact accounting/status/protocol assertions. Fresh and actual
released-schema startup twice must preserve monitor rows, schema and constraints.
`TestOaiStreamHandlerProjectsOutboundErrors` includes non-string root type
extensions and exact token totals; `TestOpenAIHandlersRejectUntypedUpstreamErrors`
and `TestChatToResponsesFailureProjectionPreservesAccounting` cover populated
untyped HTTP errors and converted failure frames without changing accounting.
`TestOaiStreamHandlerValidatesOutboundEnvelopes` covers malformed frames and
inert empty errors. `TestOpenAIImageAndAudioStreamProjectionBoundaries` exercises
both actual media handlers for error aliases, nested/populated/empty objects,
malformed frames and unchanged successful usage. The existing
`TestOpenaiImageStreamHandlerRecordsUpstreamErrorEvent` retains raw internal
evidence while checking safe wire output. The Responses accounting regression
also checks safe public stream-status copies and unchanged internal evidence.
`TestNormalizeViolationFeeErrorPreservesInternalState` checks both normalization
branches, cause identity, exclusion policy and idempotence. The existing
`TestRelayUsageReportsDatabaseMatrix` violation-fee success case checks persisted
self-visible error metadata alongside exact fee/balance/counter/event invariants
on all three primary database engines.
Run these OpenAI handlers in the focused race selector as
well as the full root suite. Scanner transport termination is first-writer:
buffered callback failures may follow an already-recorded EOF. Assert original
protocol failure through `OutcomeSnapshot` and retained error entries, then
assert returned failure-only errors or delivered partial usage and client wire
frames; do not require `EndError` to replace an earlier transport result.
Frontend viewer tests cover identity replacement, abort/retry and real drill-down.

### 7. Wrong vs Correct

Wrong: infer complete failure history from compact counts or make monitor failure
fail an already handled relay. Correct: expose bounded observed evidence with
honest metadata and keep the existing authoritative relay outcome unchanged.

## Temporary relay body and file spool

### 1. Scope / Trigger

Applies to host request-body and decoded-file temporary disk caches. This is
process-local capacity/lifetime accounting; processes must use separate paths
and assign their budgets accordingly.

### 2. Signatures

`CreateDiskCacheFile`, `WriteDiskCacheFile`, `RemoveDiskCacheFile`,
`CleanupOldDiskCacheFiles(maxAge)` and `SyncDiskCacheStats` share the live-owner
registry. `CreateBodyStorageFromReader(reader, contentLength, maxBytes)` enforces
actual streamed bytes. `NewReplayableBodyReader` gives each replay an independent
cursor. `relaykit/types.CachedFileData` calls a host-owned close callback without
importing host packages.

### 3. Contracts

Reserve actual writes atomically before growth; size headers and the advisory
`IsDiskCacheAvailable` check are not reservations. Active/replay owners protect
files independently of modification time. Final unlink failure retains occupied
bytes until a later successful removal. Stats resets reconcile surviving files
and reservations instead of inventing free capacity.

Startup and explicit stats/admission reconciliation may scan the complete cache
directory. Periodic expiry performs one `ReadDir(256)` page per pass across
tracked directories, runs every minute and targets unowned regular cache files
older than five minutes. Registration does not scan. Do not follow symlinks or
delete unrelated files. Old configured directories remain tracked while active
owners/orphans exist. This is not a distributed filesystem quota protocol.

### 4. Validation & Error Matrix

| Condition | Result |
| --- | --- |
| Chunk would exceed configured capacity | Reject before growth, preserve occupancy |
| Actual stream exceeds maxBytes despite misleading content length | Reject and release only owned resources |
| HTTP request body closes while a retry still owns storage | Close that reader only; replay remains readable |
| Unlink fails | Keep disk accounting until actual reclaim |
| Old file still has an active owner | No age-based deletion |
| Unrelated/symlink directory entry | Never remove as a cache orphan |

### 5. Good / Base / Bad Cases

Good: retries replay the same bytes while final ownership releases once. Base:
memory-only bodies retain existing semantics. Bad: decrement capacity before
unlink, trust content length, or scan every directory on each expiry tick.

### 6. Tests Required

Existing `common/body_storage_test.go` covers capacity reservations, streamed
limits, failed unlink, active/replay lifetime, directory replacement and bounded
orphan continuation. Run its disk-cache/body selectors under `-race`, plus root
tests and independent `GOWORK=off go build ./...` in relaykit.

### 7. Wrong vs Correct

Wrong: clear counters to recover from a full cache while files remain. Correct:
reconcile real occupied bytes and reclaim only unowned eligible files.
