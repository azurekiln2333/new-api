# Security audit center

## Recovery priority — 2026-12-12

The user restarted the coordinator after the previous conversation stalled in compaction and designated `E:/MyNewProjects/Temp/new-api-reset-20261212/codex-p14-recovery.md` as the recovery source. Do not read the old conversation files. Resume the existing approved work without creating another task.

- Keep p15, p16, p17 and p18 working; preserve p19's uncommitted core changes.
- Resolve the current-main conflicts in PRs #110, #112, #107 and #109 while preserving both sides of the CI and migration changes, then push new heads and verify the resulting CI.
- Complete #114 and the R57 usage-log requirements: optional 1/5-minute refresh, the shared D3 raw-request viewer, D7 IP display on desktop and mobile, and the D9 administrator-only suspected badge.
- Completion requires reviewed changes, green PR checks, merge and successful fork image publication for the resulting main commit.

## Source

User, 2026-12-12: "参照 D:\My2KProjects\sub2api 做一套独立的安全审计页出来 UI风格必须和站内保持一致 / sub2api有的安全审计功能全做完测试通 第二 你自己思考需要添加什么 全部写进trellis / 我要快速做完 这个很重要 / 现在有记录原始请求日志". Built by the fourth team: Codex gpt-6-astra and 4 Pi on `newapi/deepseek-v4.1-flash`, with no long-context requirement.

## Single source rule (mandatory)

new-api already has the `audit_logs` table (`model/audit_log.go:28`: event_id, user, actor_role, category, action, token_ref, auth_method, ip, user_agent, method, route, status, success, request_id, content, other), writers in `controller/audit.go`, the reader `controller/access_token.go:345` GetAuditLogs, the existing Audit Logs page `/usage-logs/audit`, and raw request logs. The security audit center reads and extends these. It never creates a second audit table or a second copy of request bodies. Request bodies are linked by `request_id` to the existing raw request log and shown only where raw logging already stores them.

## Part A — sub2api parity (all required, all tested)

From `D:/My2KProjects/sub2api`: `frontend/src/views/admin/AuditLogView.vue`, `backend/internal/handler/admin/audit_log_handler.go`, `backend/internal/server/middleware/audit_log.go`, `backend/internal/service/audit_log.go`, `backend/internal/handler/admin/setting_handler_audit.go`.

- A1. Automatic coverage. Every admin/root mutating request (non-GET under the admin API groups) produces one audit record through a middleware, like sub2api `NewAuditLogMiddleware`. A handler-level skip marker is available, and handlers that already write a richer record (`recordManageAudit`) are not written twice. Fields added to `audit_logs` (additive columns, three databases): `latency_ms`, `credential_masked` (masked token/session id), and `actor_email` as a display snapshot.
- A2. Filters: actor user id, actor email/username, auth method, action, HTTP method, client IP, free-text query, success/failure, time range, category. Server-side pagination.
- A3. Detail view per record, including the linked raw request (via request_id) when it exists, with secrets redacted.
- A4. Settings change diff. Saving system settings records which keys changed with before/after values, and secrets are shown only as "changed". This matches sub2api `diffSettings`.
- A5. Clear audit logs (root only) requires fresh re-authentication (TOTP/passkey/password per the existing security settings, as sub2api enforces TOTP in the handler) and leaves a tombstone record "audit cleared by X, N rows, range".
- A6. Masking. Passwords, codes, tokens, keys and cookies never appear in any audit field (AGENTS.md authentication rules). Tests assert this.

## Part B — additions (root's proposal, approved by the user's request to add what is needed)

- B1. Overview tab: counts by category and success/failure for 24h/7d, failed logins, top source IPs, and newest high-risk events.
- B2. Authentication events: login success/failure, MFA/passkey failures, password/2FA/passkey changes, session revocation, account lock, with per-IP and per-account failure bursts highlighted.
- B3. Privilege and credential changes: role changes, root/admin grants, channel key create/update/delete, API token create/delete, Key reveal/copy actions, OAuth/OIDC changes, and audit or log retention changes. Shown as a "sensitive changes" view.
- B4. Access anomalies (computed from existing logs, no new storage): admin login from an IP or country not seen in 30 days, many 401/403 from one IP, a token used from a new IP, and bursts of blocked-word or rate-limit rejections. Each anomaly links to the underlying records.
- B5. Export (CSV/JSON) of the filtered list. Root only, re-authentication required, and the export itself is audited.
- B6. Retention setting for audit logs: days, root only, re-authentication, audited. It reuses the existing log retention job pattern.
- B7. Tamper evidence: each new audit row stores an HMAC chain value (previous row hash plus this row, keyed by the stable secret as in `model/auth_cache_integrity.go`). The page shows "chain verified up to row N" and flags a break.

## Placement and UI

New page "Security audit" in the Admin sidebar group, root and audit-permission users (`authz.AuditRead`), with tabs Overview / Audit log / Authentication / Sensitive changes / Anomalies / Settings. It reuses the existing DataTable, filters, details dialog, status chips and charts of usage logs and the dashboard. The existing `/usage-logs/audit` page keeps working and links to the new page. It supports phone width, both themes and seven locales.

## Acceptance

- [ ] Every A1–A6 behaviour has backend tests; the masking tests cover every field.
- [ ] Additive migration passes on SQLite, MySQL and PostgreSQL, fresh and upgrade, twice.
- [ ] Playwright covers each tab, filtering, details, clear with re-auth, and export at 1440 and 375 in both themes.
- [ ] No second audit store; the request body comes only from raw request logs.
- [ ] Existing audit writers, the existing audit page and the auth flows behave as before (regression tests).

## Part C — content risk control and the interception log (user, 2026-12-12)

User: "看看sub2api有没有这个原始日志的记录 都是有的吧不然怎么做审计 / 一套走关键词，关键词命中了再通过ai模型审批一次 … 不通过直接网关拦截 / 第二套是异步随时在CPU资源松弛的情况下将一段时间内的原始请求日志交给ai去审查 查到哪个用户有嫌疑给我记下来 也可以完全命中直接自动封禁用户 疑似违禁特征的都记下来 然后统一呈现在安全审计拦截日志里归类好".

sub2api parity source: `frontend/src/views/admin/RiskControlView.vue` and `backend/internal/service/content_moderation*.go`. Its config (`content_moderation.go:143-170`) covers engine/model/API keys/proxy, timeout, sample rate, group scope, record non-hits, per-category thresholds, worker count, queue size, block status/message, email on hit, auto-ban with ban threshold and violation window, retry count, hit/non-hit retention and pre-hash check. Its pages show sync status, API key load, worker status and records (active/checked/allowed/blocked/errors/latency), plus unban user and flagged-hash deletion. Everything listed is in scope.

- C1. Sync path = `12-10-site-model-moderation` (#107): keyword hit, then site-model review, then allow or block at the gateway. Same engine and config; the security audit page shows its records and does not re-implement it.
- C2. Async path: background workers review raw request logs (the deduplicated store from `12-08-long-context-cpu`, so each message is reviewed once) in time windows. They run only while gateway CPU is below a configurable threshold, pause immediately above it, and never affect relay latency. Sample rate, group scope, worker count, queue size and the reviewer model are configurable, with the same review engine and prompt hardening as C1.
- C3. Suspicion and bans: each finding records user, token, request_id, category, model verdict and matched features. Per-user suspicion scores accumulate over a window. Auto-ban, off by default, bans a user when confirmed violations reach the threshold within the window, writes an audit_logs record and notifies by email/console. Unban is root only, requires re-authentication and is audited.
- C4. Flagged hashes (sub2api pre-hash check): a message hash confirmed as violating blocks the same content synchronously with no AI call. A list view allows deleting single entries or clearing all (re-auth).
- C5. Interception log tab in the Security audit page, one list categorised as keyword-blocked, AI-rejected (sync), pre-hash blocked, async flagged, auto-banned, review error. Filters cover user, category, time, model and source, and the detail links to the raw request by request_id. It also shows worker/queue/CPU-pause status and per-category counts.
- C6. Retention for hits and non-hits, and record-non-hits on/off, as in sub2api.
- Single-source rule holds: the reviewer config and engine come from C1, contents come from the raw request log store, and ban/unban/config changes go to audit_logs. No second copy of request content.
- Acceptance adds: worker pause when CPU is above the threshold (test), the auto-ban threshold/window (test), the pre-hash block without an AI call (test), unban re-auth (test), and Playwright for the Interception log tab.

## Part D — one center, reuse existing modules (user, 2026-12-12)

User: "把安全审计中心的东西整合到一块 同时不丢失原来通用日志里点击就能查阅原始日志 还有查阅原始日志的那个原始日志UI看着特别混乱 需要优化 另外 原来在请求处理那的插件 和安全审计中心有交集的 就还是沿用那个模块的插件 不要给我重复造轮子 不要各管各的 有的东西就沿用".

- D1. One Security audit center holds every security view: Overview, Audit log, Authentication, Sensitive changes, Anomalies, Interception log and Risk control. The existing `/usage-logs/audit` page becomes a link into it (same data), so there are no two audit pages to maintain.
- D2. Usage logs keep their current behaviour: clicking a log opens its details, including the raw request (`web/src/features/usage-logs/components/dialogs/details-dialog.tsx`, `request-content-section.tsx`). The Security audit center opens the same component for a request_id. There is one raw-request viewer, shared by both places.
- D3. Raw-request viewer redesign (that shared component). It gets a structured view: request summary (model, endpoint, size, time), a message list by role (system/user/assistant/tool) with collapsible long items, line wrapping and in-view search, a JSON tree view and a raw view toggle, copy per message and for the whole body, and virtualized rendering for multi-MB bodies. Secrets stay redacted. It follows the site's components and styles, works at phone width and in both themes, and a Playwright spec covers a 2.5 MB request.
- D4. Reuse the Request processing modules. Blocking and review rules are the existing request plugins: `plugins/tasks/request-filter` (the 违禁词 instance), `plugins/tasks/content-moderation`, `plugins/tasks/request-redact`, and the site-model review added in #107, managed on the existing Request processing page (`web/src/features/request-processing/`). The Security audit center does not get its own rule or reviewer config. Its Risk control tab shows those plugin instances' status and links to their settings.
- D5. The async review from Part C is an additional capability of the same plugin instances: a background stage fed from the raw request store with the CPU-idle scheduler. It is not a separate moderation system, and its records use the existing request-plugin record format (`relay/common/request_plugin.go`) so the Interception log reads one format.
- D6. Before adding any new table, endpoint or component, the PR states which existing one was checked and why it cannot be extended. Duplicates are review blockers.

## Session context for review and viewing (user, 2026-12-12)

- C2/D5 async review works per session, not per isolated message. It keeps a review cursor per session_id (last reviewed turn and message). Each run sends the new messages plus the necessary earlier context of the same session, or a rolling session summary, to the reviewer. This catches multi-turn assembly and context-induced abuse without re-reviewing turns already reviewed. Findings record session_id together with user, token and request_id.
- D3 the shared raw-request viewer offers two modes: the reconstructed single request (by request_id), and the whole session (by session_id) with its turns in order and the hits and suspicion records attached to each turn.
- The session binding and the message hashes come from `12-08-long-context-cpu` R10. Neither task builds its own.
- C4 pre-hash safety (guardrail): contextual/multi-turn violations must NOT add benign standalone messages (such as "continue" or short acknowledgements) to the global synchronous pre-hash blocklist. Only self-contained violating messages (classified self-contained above a minimum length, or root-confirmed) may enter the global pre-hash list; contextual hits only record against the session/turn and add to user suspicion.
- C2 reviewer context budget (guardrail): on giant agent sessions (600k–850k tokens), async session review sends a bounded payload (rolling session summary + recent user/assistant turns + new messages, stripping or preview-capping giant tool outputs, raw file dumps and media) so reviewer model limits and cost stay bounded.
- D7. User IP recording policy (user: "默认记住用户ip 不要做成可选项 用户界面隐藏是否记录ip的设置 我在管理面板支持设置"):
  - System-wide admin option (default ON, `true`), editable only by root/admin in the Security audit Settings tab (single source of truth, changes audited via A4 settings diff).
  - Settings conflict guardrail: use one canonical option key (`log_setting.record_ip_enabled`, default `true`) shared with `maintenance/log-settings-section.tsx` (do not create a second IP-logging option key). Also ensure `web/src/features/profile/components/tabs/notification-tab.tsx` and user settings saves remain unaffected when `record_ip_log` is hidden/ignored for non-admins.
  - Backend enforcement: `model/log.go:371,441` (and any other user log IP capture paths) follow the admin system option instead of per-user `settingMap.RecordIpLog`, so IP is recorded by default even for existing users whose personal `record_ip_log` was unset or `false`. Server-side user settings (`controller/user.go:1519`) must not allow regular users to disable IP recording.
  - Frontend: hide the "record IP" toggle in user-facing UI (`web/src/features/security/components/privacy-card.tsx` and any user profile/settings view). Expose the switch only in the admin management panel. Also display client IP directly in the general Usage Logs list (`web/src/features/usage-logs/`, both desktop table columns and mobile card view, not only inside `details-dialog.tsx`) for quick audit visibility, with proper empty placeholder and 7-locale i18n.
  - Tests: backend regressions verifying default-ON IP logging, user self-service cannot bypass it, and admin toggle works + is audited; frontend tests verifying hidden in user UI, configurable in admin UI, and IP directly visible in the Usage Logs list (desktop + 375px).
- D8. Automatic cleanup of invalid/zombie login sessions when `SESSION_SECRET` changes (user: "更新后会话过期也行 僵尸会话检测失效直接全清空 / 记住不要影响审计日志"; OWASP ASVS compliant):
  - Never persist `SESSION_SECRET` itself. Compute a non-reversible domain-separated fingerprint of the active `SESSION_SECRET` (e.g., `HMAC-SHA256(SessionSecret, "user_session_signing_key_fp_v1")` truncated/hex).
  - Record that fingerprint on issued `user_sessions` rows (additive nullable column, verified on SQLite, MySQL, PostgreSQL) or compare against persisted active-key fingerprint on startup.
  - On startup (when `SESSION_SECRET` changed/rotated or ephemeral default regenerated), automatically clear/revoke all stale `active` rows in `user_sessions` whose signing-key fingerprint does not match the active `SESSION_SECRET` (and clear stale session cache entries) so no unusable zombie sessions remain in the session list.
  - MUST NOT modify or delete any rows in `audit_logs` (or usage/raw logs).
  - Tests: regression tests proving (a) restart with identical `SESSION_SECRET` preserves active sessions, (b) restart with a different `SESSION_SECRET` clears all zombie sessions from `user_sessions` / `ListLoginSessions`, and (c) `audit_logs` remains 100% untouched.
- D9. Prominent admin-only "Suspected" (`疑似`) badge in general Usage Logs & Security Audit ingestion for `request-filter` allow-and-flag (`observe`) hits (parallel with `12-08-long-context-cpu` R9):
  - Contract alignment with `wAC:p1A` / `wAC:p1D` (R9): when `request-filter` runs in `observe` (allow & flag suspected) mode, the request passes upstream and emits `findings` + suspected/observe marker on the existing `relay/common/request_plugin.go` record/step.
  - Security Audit Center ingestion: surface these allow-and-flag hits in the Interception/Risk log clearly tagged as `Suspected` / `Observe` (distinct from hard-blocked `Rejected`), linked to the shared raw-request / session viewer.
  - General Usage Logs prominent badge (`web/src/features/usage-logs/components/columns/common-logs-columns.tsx:737`, `request-plugin-record.tsx:525`, plus mobile card/row view): render a high-visibility amber/red **`Suspected` (`疑似`)** badge directly on the log row when an allowed request has suspected filter findings — strictly gated on **`isAdmin`** (hidden from regular non-admin users so users cannot probe or reverse-engineer keyword rules). Clicking into details shows matched rule/keywords inside the existing admin-only `RequestPluginAdminSteps` section.
  - Tests: Vitest + Playwright (desktop 1440 + mobile 375, light + dark) verifying admin sees the prominent `Suspected` badge & matched rule details while non-admin users do NOT see internal rule names/keywords or admin suspicion markers; backend test verifying allow-and-flag hits are recorded in audit/interception queries without blocking the upstream request.
