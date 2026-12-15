# C2/C6 config mapping — sub2api content moderation → existing new-api request-plugin instances

Scope: research note for the security-audit task (`.trellis/tasks/12-12-security-audit`).
It answers two questions before any C2/C6 code is written:

1. Which sub2api configuration items already have a home in new-api?
2. Where there is no home, is a new one justified, or can an existing surface be
   extended?

All symbol references below were verified in the worktrees named at the end. No
API below is assumed to exist.

## 1. Source configuration (sub2api)

`D:/My2KProjects/sub2api/backend/internal/service/content_moderation.go:154-175`
(`ContentModerationConfig`) and the request/update DTOs at `:291-306`:

| sub2api field | Meaning |
|---|---|
| `enabled` | moderation on/off |
| `mode`, `base_url`, `model`, `api_key`/`api_keys`, `proxy_id`, `timeout_ms` | reviewer call target |
| `sample_rate` | fraction of requests reviewed (async path) |
| `all_groups`, `group_ids` | group scope |
| `record_non_hits` | store non-hit records |
| `thresholds` | per-category score thresholds |
| `worker_count`, `queue_size` | async worker sizing |
| `block_status`, `block_message` | rejection shape |
| `email_on_hit`, `auto_ban_enabled`, `ban_threshold`, `violation_window_hours` | notification and auto-ban (C3) |
| `retry_count` | reviewer retries |
| `hit_retention_days`, `non_hit_retention_days` | C6 retention |
| `pre_hash_check_enabled`, `blocked_keywords`, `keyword_blocking_mode` | C4 pre-hash / keyword stage |
| `model_filter` | which models are reviewed |
| `cyber_policy_exclude_from_ban_count` | ban counting |

`sample_rate`, `worker_count`, `queue_size`, `record_non_hits`,
`hit_retention_days`, `non_hit_retention_days` are exactly the C2/C6 items.

## 2. Existing new-api surfaces (verified)

`setting/request_plugin_setting/config.go:27-46` — an instance already carries:

```go
type Instance struct {
    ID, Name, Plugin string
    Enabled, Global  bool
    Groups, Models   []string          // group + model scope
    Config           json.RawMessage   // the plugin's own configSchema
    PluginScope      *Scope            // confirmed models/channel types
}
```

- Group scope → `Instance.Groups` (sub2api `all_groups`/`group_ids`).
- Model filter → `Instance.Models` / `PluginScope.Models` (sub2api `model_filter`).
- Reviewer target, thresholds, rejection shape, keyword stage, category list →
  the plugin's own `configSchema`:
  `plugins/tasks/content-moderation/plugin.js:26-118` already defines `url`,
  `apiKey`, `model`, `scope`, `images`, `categories`, `replies`;
  `plugins/tasks/request-filter/plugin.js` owns the blocked-word list.
- Per-instance records → `relay/common/request_plugin.go:26-72`
  (`RequestPluginStep`, `RequestPluginRecord`), capped by
  `CapRequestPluginRecord` (`:145`), stored in `LogOther` via
  `service/log_info_generate.go:177-185` under `request_plugins`.
- Retention for raw bodies → `setting/operation_setting/log_setting.go:32-36`
  (`retention_days`, `request_content_retention_days`,
  `request_content_enabled`, `request_content_max_bytes`,
  `request_content_capacity_bytes`).

## 3. Gap table

| sub2api item | new-api home | Gap | Decision |
|---|---|---|---|
| `enabled` | `Instance.Enabled` | none | reuse |
| `all_groups`/`group_ids` | `Instance.Groups` | none | reuse |
| `model_filter` | `Instance.Models`, `PluginScope.Models` | none | reuse |
| `base_url`/`model`/`api_key`/`timeout`/`thresholds`/`block_*` | plugin `configSchema` | `content-moderation` has no `thresholds`, `timeout_ms`, `block_status`/`block_message`; it rejects with a fixed code | extend the plugin's `configSchema` (a plugin change, not a new config surface) |
| `record_non_hits` | — | no switch; the request plugin only records what it acted on | needs an instance-level async option; no existing field |
| `sample_rate` | — | nothing samples requests today | needs an async-only option |
| `worker_count`/`queue_size` | — | no per-instance worker pool | needs async-only options |
| `hit_retention_days`/`non_hit_retention_days` | `log_setting.retention_days` and `request_content_retention_days` cover the raw body and the log row, not a per-category audit retention | no per-hit/non-hit retention | arguably covered by B6 audit retention; a separate hit/non-hit pair needs justification |
| `retry_count` | — | no reviewer retry policy | reviewer-host concern (#107), not a plugin config |
| `pre_hash_check_enabled`/`blocked_keywords`/`keyword_blocking_mode` | `plugins/tasks/request-filter` | keyword stage exists; no confirmed-hash cache (C4) | C4 needs its own store decision, not part of C2 |
| `email_on_hit`/`auto_ban_*`/`violation_window_hours` | — | C3 scope | out of C2/C6 |
| `proxy_id` | — | no per-instance proxy binding in the plugin config | out of C2 (belongs to the IP/proxy task) |

## 4. Reuse conclusion

- Six of the C2/C6 items have **no existing home**: `sample_rate`,
  `record_non_hits`, `worker_count`, `queue_size`, and the hit/non-hit retention
  pair. Everything else maps onto `Instance` fields or the plugin `configSchema`.
- The justified extension point is the **existing instance configSchema**, not a
  new settings table: the async options belong to the instance that owns the
  review, exactly as the sync options do today. Adding a new global settings
  block would duplicate per-instance configuration and break D4 (the Security
  audit center does not get its own rule or reviewer config).
- Retention is the exception that needs a decision: `log_setting` already owns
  body and log retention, so a per-category hit/non-hit retention either extends
  `log_setting` or is dropped in favour of B6's audit retention. It must not
  become a third retention system.

## 5. Dependency status (verified, not assumed)

| Dependency | State | Evidence |
|---|---|---|
| #107 guarded reviewer host | not implemented | `plugins/` and `service/` contain no site-model reviewer; `12-10-site-model-moderation/task.json` status `planning` |
| R10 session/cursor primitives | WIP on another worktree, not merged into this branch | `E:/MyNewProjects/Temp/new-api-perf-rawlog-dedup-20261212/model/log_request_session.go` exists there only; this branch has no `model/log_request_session.go`. Its `RequestReviewClaim/Lease/Position`, `ClaimRequestReview*`, `RenewRequestReview*`, `AdvanceRequestReview*`, `ReleaseRequestReview`, `GetRequestReviewCursor`, `RequestReviewOperationID` are real symbols **on that branch**, commit `417b5e514` base |
| `ReadRequestSession` / `GetRequestTurn` | not present even on the R10 branch | `rg "^func [A-Z]" model/log_request_session.go` on that worktree lists no such function; §7.6 of `research/r10-interface-freeze.md` is still a proposal |

Consequence: C2 cannot be completed in this worktree. What is implementable and
testable without inventing symbols is the payload budget/coverage policy and the
CPU-idle scheduler gate, which is what the current branch contains. The pipeline
that claims, loads, reviews and advances stays behind interfaces
(`ReviewTurnSource`, `ReviewCursorStore`, `ReviewResultSink`, `ReviewReviewer`)
until the two owners publish their functions.

## 6. ClickHouse B7 evidence (next block)

Collected for the storage decision, not implemented:

- `WriteAuditLogEntry` (`model/audit_log.go:190-216`) writes ClickHouse rows
  through the native driver with an encoded `other` column and no unique key, so
  an event replay writes a second row (documented at-least-once).
- The relational chain takes its sequence from the checkpoint row lock inside the
  same transaction as the insert. ClickHouse has no transaction, so the same
  guarantee cannot be reproduced there.
- The existing outbox (`model/audit_outbox.go`) already owns delivery retries with
  a lease, and the primary database is always relational, so a reserved
  sequence/hash could be minted there and replayed on the ClickHouse sink; rows
  reserved but not delivered are a `pending_delivery` gap, not tampering.
- That change alters current ClickHouse audit behaviour (dedup on the sink), so it
  needs root approval with the boundary evidence above before implementation.
