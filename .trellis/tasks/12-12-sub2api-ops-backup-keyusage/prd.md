# Sub2API Parity Part 2 — Ops Monitoring & Alerts, One-Click Backup/Restore & Public Key Usage Lookup

Category: **Ops & Operations Parity** (queued P2, independent of relay hot path) | Priority: **P2** | Reference source: `D:/My2KProjects/sub2api` (port behavior to new-api GORM + React 19/Base UI/Tailwind 4; all builds, tests, Playwright & 3-DB checks run in GitHub Actions only).

## Goal

Port `sub2api`'s three high-value operations/management modules into `new-api` cleanly without adding CPU overhead to the relay hot path.

## Modules (split into independent child PRs if needed)

### M1. Ops Monitoring Dashboard, Alert Rules & System Logs
- Reference: `D:/My2KProjects/sub2api/frontend/src/views/admin/ops/OpsDashboard.vue` & `backend/internal/service/ops_*.go`.
- **Real-time Ops Dashboard (Admin)**:
  - Live throughput, error-rate & channel switch-rate trends, P50/P95/P99 latency histograms, error distribution breakdown with request/error detail drilldown, and composite gateway health score.
  - Reuse `new-api`'s existing durable usage/error tables + lightweight bounded in-memory sliding windows (strictly off the relay hot path; zero extra per-request DB writes or large allocations).
- **Custom Alert Rules & Scheduled Reports**:
  - Admin CRUD for threshold alert rules (error rate, p95 latency, CPU pressure, channel unavailability) with cooldown/dedup, persisted alert event history, and email/webhook notifications.
  - Optional scheduled daily/weekly ops digest email.
- **Controlled System Log Viewer**:
  - Admin-only paginated view of bounded ring-buffered / retained system logs with redaction of secrets/tokens and configurable retention.

### M2. Admin One-Click Backup & Restore
- Reference: `D:/My2KProjects/sub2api/frontend/src/views/admin/BackupView.vue` & `backend/internal/service/{backup_service,backup_archive,backup_restore_state,backup_retention}.go`.
- **Root-only, OWASP-compliant sensitive action**: require root authorization + explicit confirmation/re-auth (per AGENTS.md Authentication Security) and record full audit log events (never logging secrets or dump contents).
- **Cross-DB Safe Export & Restore**:
  - Support SQLite, MySQL >= 5.7.8, and PostgreSQL >= 9.6 (portable logical/structured archive with SHA-256 checksum & schema version metadata; reject incompatible/corrupted archives cleanly).
  - Global operation lock (`system_operation_lock`) preventing concurrent restores; automatic pre-restore safety snapshot; configurable retention cleanup; download & inspect archive metadata from UI.
  - Verified on all 3 databases (fresh + backup + mutate + restore + verify data/constraints intact) in GitHub Actions.

### M3. Public No-Login API Key Usage Lookup Page
- Reference: `D:/My2KProjects/sub2api/frontend/src/views/KeyUsageView.vue`.
- **Admin-toggleable public page** (e.g. `/key-usage`, default configurable in System Settings):
  - Any user/customer with an API Key can inspect that key's remaining quota, used quota, unlimited flag, expiration date, status, recent 24h/7d usage summary, and recent sanitized usage log entries **without logging in or creating a session**.
- **OWASP ASVS Security Controls (Mandatory)**:
  - Strict IP + key-hash rate limiting and optional Turnstile bot protection on lookup endpoints to prevent brute-force key enumeration.
  - Uniform generic error response for invalid/expired/missing keys (no enumeration oracle).
  - Never expose full plaintext key in responses/URLs (use `POST` body, never query string!), never expose owner email/username, internal channel IDs, upstream URLs, or raw upstream error details.
  - Never log submitted raw API keys in server/audit/access logs.

## Hard Constraints

- **Zero relay hot-path degradation**: Ops metrics must stay bounded and lock-free/low-overhead so they never contribute to 2C2G CPU spikes.
- **3-Database compatibility**: SQLite, MySQL >= 5.7.8, PostgreSQL >= 9.6 verified fresh + upgrade + idempotent in GitHub Actions.
- **Frontend reuse**: React 19 + TanStack + Base UI + Tailwind 4, shared components first (`web/AGENTS.md`), all 7 locales, Playwright 1440 + 375 (light + dark).

## Acceptance Criteria

- [ ] M1: Admin Ops Dashboard renders throughput/latency/switch-rate/error charts, health score, alert rules CRUD + alert event firing, and redacted system log viewer with zero hot-path overhead.
- [ ] M2: Root-only Backup & Restore creates checksummed archives, enforces retention & lock, restores cleanly across SQLite/MySQL/PostgreSQL, and records sanitized audit events.
- [ ] M3: Public Key Usage Lookup works via `POST` without login, enforces rate limiting & anti-enumeration, and leaks zero secrets/owner/channel metadata.
- [ ] All 7 locales updated; Go backend + 3-DB + Vitest + Playwright (1440 + 375, light + dark) pass in GitHub Actions.
