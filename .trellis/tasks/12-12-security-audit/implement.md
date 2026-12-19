# Implement — security audit center (fourth team: Codex + 4 Pi on deepseek-v4.1-flash)

Each Pi reads `AGENTS.md`, `web/AGENTS.md`, this task's `prd.md`, the named sub2api files and new-api's `model/audit_log.go`, `controller/audit.go`, `controller/audit_actor.go`, `controller/access_token.go` (GetAuditLogs), the existing audit page under `web/src/features/usage-logs/`, and the raw request log code. No long-context target applies to this team. Tests come first, and the frontend gets Playwright. No local product commands; Actions only. Report to the team's Codex and keep going without waiting.

| Pi | Slice | Depends on |
|---|---|---|
| 1 | A1 middleware + additive columns + A6 masking + B7 HMAC chain (backend core, one PR) | — |
| 2 | A2/A3 list/filter/detail API (linked raw log), A4 settings diff, A5 clear with re-auth + tombstone, B5 export, B6 retention (backend API, one PR) | Pi 1's columns; branch on Pi 1 |
| 3 | B1 overview, B2 auth events, B3 sensitive changes, B4 anomalies: query/service layer over existing tables only (backend, one PR) | — |
| 4 | One security center, all tabs, shared raw viewer, legacy audit entry, generated locales, Vitest + Playwright (one PR) | APIs from 2 and 3; R10 session reads for the shared viewer |

Merge order: 1 → 2 → 3 → 4. Each PR is reviewed by a fresh Pi session (bugs only), and merges after the three-database CI is green. The Codex reports to Claude (`wAC:pN`) only on merge, release, a user decision, or a block longer than 1 hour.

Goal: a standalone Security audit page with every sub2api audit capability plus B1–B7, built only on new-api's existing audit and raw-log data, consistent with the site UI.

## Current priority and follow-on ownership (2026-12-12)

Part D and the session addendum supersede the earlier six-tab and separate risk-control designs. Preserve the existing usage-log detail entry and extend its `request-content-section.tsx`; the old audit route becomes an entry to the center. The eight tabs are Overview, Audit log, Authentication, Sensitive changes, Anomalies, Interception log, Risk control and Settings. Audit retention and D7 IP recording controls remain available in Settings.

Finish and release each A/B slice before starting its follow-on implementation. Root owns Git, PRs, CI, merges and releases; a Pi reports TESTS READY and keeps implementing, then reports RELEASED and continues the next item. Test-only commits precede implementation commits and have an observed Actions failure. Idle/done panes receive their next item within five minutes.

| Owner | Follow-on work | Required reuse / dependency |
| --- | --- | --- |
| p15 | C2/D5 background session review and CPU pause | Same request-plugin instance, public #107 guarded host, R10 session/turn/message cursor. No separate engine, content store or hash pipeline. |
| p16 | C3/C6 suspicion, default-off auto-ban, root/proof unban, lifecycle and settings integration | Existing user status/cache invalidation, audit outbox, Request processing instance settings. No second rule editor or middle deletion from the audit chain. |
| p17 | C4/C5 safe pre-hash integration and unified interception query projections | R10 message hashes and existing request-plugin record format; contextual findings remain session evidence. |
| p16/p17 C3+C4 (2026-12-18) | Delivered on `feat/c3-c4-autoban-prehash-20261218`: model/security_audit_risk.go, service/audit_risk.go, relay/requestplugin/audit_risk.go, controller/security_audit_risk.go, setting/operation_setting/audit_risk_setting.go; routes + proof scopes + migration + tests. | Auto-ban default off; only confirmed rejecting verdicts score; root-only `audit.unban`; global pre-hash blocks synchronously before review; contextual/short messages never admitted automatically. |
| p18 | D1-D4 center and shared viewer, then C5/Risk control presentation | Existing Request processing status/settings links; request_id and session_id viewer modes; real-backend Playwright. |
| p19 | Fresh-session bug-only PR review, then next PR or focused regression review | Findings are actionable file:line reports. WIP gaps are distinct from defects in released code. |

## Shared dependencies and acceptance

- #107 owner `wAC:pY`, implementation owner p0: reuse the same public host extracted from `Plan.reviewModel`. `jsplugin.ReviewModelRequest`/`ReviewModelResult`, `request_plugin_setting.instances`, and `request_plugin.review.update` remain authoritative. Preserve secret/cache/rate-limit/timeout/one dispatch and normal billing. Public Go signature and dependency commit must be received before wiring the caller.
- R10 owner is now `wAC:p1A`, with `wAC:p1E` implementing it. Consume its request reconstruction, session binding, ordered turn/message identities and hashes. Do not add competing session inference, hashes or raw storage. Keep the existing request_id read contract.
- Async review advances a cursor per plugin instance/session only after its findings are durably recorded. Review new messages with necessary earlier context or a rolling summary; retries/restarts must not double-count already reviewed turns. Freeze the persistence and concurrency contract with R10 before implementation.
- A 600k–850k-token session must produce a bounded reviewer payload: rolling summary, recent user/assistant turns and new messages, with large tool/file/media data stripped or preview-capped. Tests assert actual coverage and budget bounds.
- Only a self-contained violation above the configured minimum length, or a root-confirmed message, enters the global pre-hash list. Contextual violations and benign continuations remain session/turn evidence and suspicion; tests cover the same short message in benign and abusive contexts.
- D3 browser coverage includes a 2.5 MB request, both request/session modes, per-turn findings, collapse/search/tree/raw/copy, 375/1440 widths and light/dark themes. The general usage-log viewer entry remains covered.
- Every new table, endpoint or component must name the existing candidates inspected and explain the specific extension gap in the PR. Duplicate configuration, event storage and request-body copies block review.

Parity inventory: `research/part-c-parity.md`. It describes sub2api capabilities; the latest PRD and reuse constraints determine their implementation here.

## D7 and R10 coordination decisions

- p16 owns the global `log_setting.record_ip_enabled` option, default true; existing personal `record_ip_log` does not override it. Use the existing GET `/api/option/` defaults and PUT `/api/option/batch` mutation path with A4 audit diff. No additional D7 API or config source.
- p18 hides the personal IP toggle, composes the existing LogSettingsSection IP control in Security audit Settings, and shows IP in the usage-log desktop table and 375px cards. Preserve unrelated settings and add seven-language/browser coverage.
- R10 primary cursor/claim metadata and C2 completion fencing are recorded in `research/r10-root-contract.md`; results remain existing audit outbox/request-plugin events, content remains the R10 raw store. HTTP context defaults to 0 with maximum 50; C2 explicitly requests 8 metadata turns and bounds review Text to 96KiB under the shared host cap.
- No implementation SHA for R10 or the extracted #107 public host has been delivered at this checkpoint. Interface proposals do not count as compiled dependencies.

## D8/D9 and clear ordering decisions

- D8 belongs to p17's events slice, with the native checker owning its final epoch/session/cache/heartbeat implementation and tests. Reuse one durable epoch metadata table with a fixed head row and retired fingerprints; serialize authority and revocation in one primary transaction. Retry skipped rotation from the existing heartbeat. Retired local keys must not authenticate from an old cache namespace or issue fresh sessions. Existing audit/usage/raw rows remain untouched.
- D9 backend interception projection belongs to p17; desktop/mobile badges and administrator-only details belong to p18. Consume p1A/p1D's `RequestPluginStep.HitAction` (`reject` or `observe`) only from existing administrator request-plugin steps. Common users receive neither markers nor private findings. Contract tests do not imply the unmerged writer is integrated.
- Clear has no new fence table. Extend the existing audit checkpoint with a MAC-covered `OutboxFenceSeq`. Acquire the checkpoint before capturing the primary outbox maximum ID; when DB and LOG_DB share the store, read through the same transaction. Watermark, deletion, generation seal and surviving tombstone commit together. Deliveries compare the checkpoint watermark under its lock; a failed clear cannot discard pending obligations.
- C4 self-contained classification comes from trusted review results or an authenticated root confirmation, while message identity comes from R10. A positive numeric user ID alone is not root authorization. Separate unready C4 migration changes from the released D8 migration.
- #107 proposed public host is `requestplugin.ReviewModel(ctx, ReviewActor{UserID, SourceRequestID, DryRun}, instanceID, selectedText) jsplugin.ReviewModelResult`; wait for the actual source SHA before integration, preserving its saved-instance guards and normal billing.

## R57 frontend-first ownership and CI recovery (2026-12-12)

Frontend work proceeds from the backend design/PR contract with mocked unit responses. Run real-backend Playwright after the dependencies land. Each owner keeps two consecutive items and moves on after delivery; root owns Git, CI and integration. The main checkout task files are authoritative when a feature branch has an older copy.

| Owner | Exclusive frontend paths / responsibility | Consecutive items |
| --- | --- | --- |
| p15 | Usage-log refresh hook, toolbar and new-row transitions; avoid p17 row/column files | Release budget regression fix; implement optional 1/5-minute refresh and new-row transition; cover hidden-page/error/in-flight behavior |
| p16 | Security audit risk-control/settings/IP-policy tabs and their tests | Show existing plugin/runtime state from contract mocks; permission and existing proof flows for settings/unban |
| p17 | Usage-log columns, mobile card/row, request-plugin-record and their tests | D7 visible IP and D9 collapsed admin-only badge; matched rule/category/count detail and privacy regression |
| p18 | Shared request-content viewer/section/library; center overview/auth/sensitive/anomalies/detail/filter/layout, API/types and locales | Release request-mode center; session/turn/findings mock UI and large-body search/tree/raw/copy regression |
| p19 | Independent review and concrete core CI repairs | Repair core redaction/chain/fixture failures; then fresh-session frontend review |

- Separate native checkers handle #110 API repair, #112 C5 source/category contracts, and independent UI/R54 checks while original Pi continue frontend work. No overlapping edits.
- Shared `TestModelChannelPriorityDatabaseMatrix` hidden-only failure is owned by pJ in #120 (`c842017b371cf0a4d5df2a3a7e3cbdfb063809bd`). Merge its main fix after approval checks pass; do not duplicate changes to routing production.
- #107 host source is now committed as `4d1e093aa`. Its build is not yet verified. Verdict has allowed/violates, category and failure, but no trusted self-contained flag; a violates result alone must not admit a global pre-hash identity.
- C5 source/category filtering extends the existing admin request-plugin step projection. Unknown plugin observe markers do not establish asynchronous review provenance.
- R54 tests are in #121 (`7440f350e`), covering retained history and warmed credential rejection. The current application has no root restore action; direct ORM recovery is only a storage assertion, not an implemented recovery API.
