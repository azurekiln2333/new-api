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
