# Research: root-accepted R10 review coordination contract v2

- Query: persist root's accepted C2/D5 cursor, fencing, coverage and private evidence decisions, with the D6 alternatives evaluation.
- Scope: internal decision record; research-only, no product implementation.
- Date: 2026-12-12
- Status: **accepted design proposal v2; no implementation SHA or passing CI evidence.** This document does not invent Go signatures.
- Active parent: `.trellis/tasks/12-08-agent-work-takeover`; child: `.trellis/tasks/12-12-security-audit`.

## Findings

### 1. Owners and shared boundaries

- Root: wAC:p14. R10 session binding, canonical message hashes, reconstruction and read/progress APIs: wAC:p1A / Pi wAC:p1E. p1E does not write findings. C2 worker consumes those APIs; it does not infer another session or hash messages again.
- #107 guarded public review host: wAC:pY / p0. Background review must retain secret protection, originating-user rate limit, timeout, cache/policy binding, one upstream dispatch, normal review-key billing and server-only recursion protection. It must not call a private lower-level relay callback to skip these controls.
- Configuration remains in existing `request_plugin_setting.instances` (`setting/request_plugin_setting/config.go:13,28`); the center's Risk control tab displays status and links to existing Request processing settings.
- Current root UI decision: eight tabs — Overview, Audit log, Authentication, Sensitive changes, Anomalies, Interception log, Risk control, Settings. D7 keeps the default-on system IP recording control in Settings. C/D plan integration was updated in417b5e514; six-tab-only notes are obsolete.

### 2. Accepted primary metadata table and rejected alternatives

Root accepts a primary-database `RequestSessionReviewCursor` **coordination metadata** table. Only identifiers, hashes, lease/fence and cursor/progress fields belong there. It contains no request bytes, model prose, review findings, reviewer credentials or rolling-summary text. It is neither a second audit event store nor a second content store.

The consumer is the configured plugin instance plus policy revision. Cursor/claim identity also includes the authorized tenant/user/token/session scope and exact new turn/message boundary supplied by R10; do not coalesce unrelated tenants or policies. Actual SQL keys/index layout and Go signatures are for the owning implementation to freeze and validate on SQLite/MySQL/PostgreSQL.

| Existing candidate checked | Concrete gap / decision |
| --- | --- |
| `model/audit_log.go:28` AuditLog; `model/audit_outbox.go:125` EnqueueAuditEventTx | audit_logs holds immutable audit events, not mutable lease/cursor state. Results continue here through the existing outbox; cursor metadata is separate. |
| `relay/common/request_plugin.go:43,54,138,145` public RequestPluginRecord | Public record must not carry private reviewer metadata; it is capped at32 entries/8KiB and can truncate, so cannot be durable completion state. Rejected. |
| `model/option.go:25,430,473`; `controller/option.go:84,96` | Option is durable configuration, publishes OptionMap and sync tasks, and generic read/write surfaces expose normal keys. Cursor churn is not config. Earlier internal Option-cursor proposal is rejected. |
| `model/system_task.go:48,246,342`; `service/system_task.go:410` | Task payload/state and existing heartbeat can inform scheduling; task history cleanup keeps latest per type, not all session completions. Durable cursor in history is rejected. |
| `model/system_sync_task.go:65`; `model/system_task.go:38,418` | Permanent options sync anchor is not a task lease and cannot become the review cursor/claim. |

This is the explicit D6 rationale for the metadata table. All earlier research examples using Option rows or SystemTask.State as durable session cursor storage are superseded, not alternative implementations to ship.

### 3. Claim and database-time fencing

1. Each attempt obtains a fresh unique claim token. Claim token is ownership, not logical operation identity. Lease TTL is60s; renewal every20s. Expiry and renewal use **database time**, not a worker/node clock. The existing task lease pattern uses process timestamps (`model/system_task.go:375,418,473`) and is evidence of ownership fencing only; it must not be copied as proof of DB-time semantics.
2. Claim/renew/complete compare exact consumer, tenant/session boundary, claim token and unexpired lease. Expired/lost ownership cancels review work. A late former owner cannot commit a result, suspicion delta, ban, notification obligation or cursor advancement. Do not hold a database lock during model/network work.
3. Stable `operation_id` derives from consumer instance+policy revision, authorized tenant/session identity and exact new boundary. It **excludes claim token**, so reclaimed attempts refer to the same logical review. Boundary inputs use R10 identity/hash interpretation.
4. CPU pause cancels/stops new work per C2 and preserves the unreviewed boundary; it does not mark a turn complete. Use valid fresh measured CPU usage, not the three-consecutive overload admission boolean (`common/system_monitor.go:48,76,168`).

### 4. Result/cursor commit and recovery

- Before any authoritative result/score/ban/cursor write, enter a primary transaction and fence the exact current live claim using DB time. Within that transaction enqueue the admin result through existing `EnqueueAuditEventTx` and commit progress. The existing API accepts a caller transaction (`model/audit_outbox.go:125`) and the outbox event_id has a unique index (`:66`), so primary cursor plus durable result obligation can commit together.
- The LOG_DB sink append is later delivery, not part of that primary transaction. The record is the existing audit event, not a second result table. Stable operation/event identity prevents duplicate logical result obligations and supports recovery. Root's design does not promise atomic primary/LOG_DB commit.
- Recover by stable operation_id: an already durable matching result/obligation advances/reconciles progress without another review or duplicate score/ban/email. Reclaimed claim token does not create a new logical operation. Any penalty/notification integration must obey the same primary fence/idempotency before side effects are delivered.
- If dispatch outcome is unknown and no authoritative result is recoverable, retain **pending unknown**. Do not silently mark reviewed or blindly redispatch and claim exactly-once network behavior. The accepted contract guarantees fenced durable completion and logical-effect idempotency; it is not an exactly-once network-call promise. #107 in-memory verdict cache alone cannot repair process-crash uncertainty.
- Keep cursor retirement under R10 session-liveness/retention semantics. C6 metadata cleanup must never delete an interior audit-chain event or recompute/re-sign history.

### 5. Read context, worker budget and coverage

- HTTP session context default0, maximum50. This is viewer/read context policy, not the worker's default.
- Worker requests explicit8 context turns. Effective review Text budget96KiB, under guarded host maximum128KiB. Host prompt/output/deadline budgets remain authoritative independently.
- Prioritize the new suffix, then recent relevant user/assistant context; bound or omit giant tool outputs, file dumps and media with previews. Huge600k–850k-token sessions are never copied wholesale into a reviewer call.
- Report exact included turn/message boundaries, newly reviewed indices, omitted/previewed context and budget coverage. If a suffix cannot fit, keep its unreviewed remainder explicit; do not advance beyond reviewed content or claim full coverage. Do not add a new summary store. An existing owner-provided summary may be consumed only within its approved lifecycle.

### 6. Private per-turn evidence shape

Use existing administrator `RequestPluginStep` (`relay/common/request_plugin.go:23,26`), with a compatible admin review extension. Existing separation is concrete: `service/log_info_generate.go:93` writes Steps under admin_info.request_plugins, while `:180` writes public RequestPluginRecord separately and caps it. Async result envelopes use this administrator Step format through the existing audit outbox.

Required private review metadata: `operation_id`, `source`, `session_id`, `turn_seq`, `message_indices`, `verdict`, `category`, `suspicion_delta`, `self_contained`, `coverage`, plus string `event_id` and `request_id` linkage. Preserve configured instance/plugin/version/stage identity. No raw request content, credential, prompt, provider output or free-form model prose is stored in metadata. p1E read/progress APIs attach existing evidence; they do not become findings writers.

- C3 uses the existing closed verdict/category. Suspicion delta and confirmed-violation count are separate; do not invent model probability/confidence. Auto-ban remains default off and counts confirmed violations within its window.
- C4 allows root-confirmed promotion; automatic promotion requires self-contained violation plus the root-frozen minimum length. Contextual violations bind session/turn and suspicion only; benign continuations never enter the global blocklist.

### 7. Administrator target authorization

Actor identity and reviewed target identity are different. An administrator inspecting another user's audit request must derive target user/token from the **authorized audit target or exact surviving log/session link**, then call R10 with that target scope; using the root actor as target returns wrong data and can defeat intended isolation. Target user ID must be positive. A legitimate token ID 0 (for example a console session request) is an exact `token_id = 0` filter, never an unrestricted wildcard. Missing tenant scope fails.

Existing evidence: `model/log_request_detail.go:668,698` requires a surviving ref/request/user link before decoding; `controller/log.go:18` explicitly says a random reference or display ID is not authorization. New session/read/progress APIs must preserve authorized target binding, permission checks and retention fencing. A caller-supplied user/token or session string cannot grant access by itself.

### 8. Validation acceptance for implementation owners

Actions must exercise real SQLite/MySQL/PostgreSQL: fresh/upgrade twice, table/index preservation, concurrent claims, renew with DB-time skew, expired-owner late return, primary transaction rollback of both outbox+cursor, idempotent operation recovery, unknown dispatch outcome, CPU high/stale pause, context0/max50 versus explicit worker8,96KiB budget with exact coverage, cross-tenant/user/token/policy isolation, authorized non-root-target lookup and target0 denial. Verify no private metadata enters public plugin records and no content/summary/secret is stored in cursor metadata. No such tests were executed by this research task.

## Caveats / Not Found

- This document records root's accepted proposal, not an implementation/release. R10 v3 names ClaimRequestReview, RenewRequestReview, AdvanceRequestReview, ReleaseRequestReview, GetRequestReviewCursor and RequestReviewOperationID, using LogRequestReviewCursor metadata. No implementation SHA exists in this handoff. The context-only Advance signature still needs a transaction-aware fence/advance entry point before it can commit atomically with EnqueueAuditEventTx; two independent context calls do not provide that guarantee.
- A database-time predicate and unique per-attempt claim token are requirements, not proven by existing task leases. Do not claim the old helper already supplies these semantics.
- Exact suspicion weights and minimum self-contained message length remain root-owned numeric decisions; this record does not invent them.
- No Git mutation, product command, formatter, test, build, dependency installation or database execution occurred.
