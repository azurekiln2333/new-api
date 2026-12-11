# Security audit center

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
