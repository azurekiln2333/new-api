# Implement — security audit center (fourth team: Codex + 4 Pi on deepseek-v4.1-flash)

Each Pi reads `AGENTS.md`, `web/AGENTS.md`, this task's `prd.md`, the named sub2api files and new-api's `model/audit_log.go`, `controller/audit.go`, `controller/audit_actor.go`, `controller/access_token.go` (GetAuditLogs), the existing audit page under `web/src/features/usage-logs/`, and the raw request log code. No long-context target applies to this team. Tests come first, and the frontend gets Playwright. No local product commands; Actions only. Report to the team's Codex and keep going without waiting.

| Pi | Slice | Depends on |
|---|---|---|
| 1 | A1 middleware + additive columns + A6 masking + B7 HMAC chain (backend core, one PR) | — |
| 2 | A2/A3 list/filter/detail API (linked raw log), A4 settings diff, A5 clear with re-auth + tombstone, B5 export, B6 retention (backend API, one PR) | Pi 1's columns; branch on Pi 1 |
| 3 | B1 overview, B2 auth events, B3 sensitive changes, B4 anomalies: query/service layer over existing tables only (backend, one PR) | — |
| 4 | Frontend page with all tabs, sidebar entry, locales through the generator, Vitest + Playwright (one PR) | APIs from 2 and 3; start from the agreed response shapes in their PR descriptions |

Merge order: 1 → 2 → 3 → 4. Each PR is reviewed by a fresh Pi session (bugs only), and merges after the three-database CI is green. The Codex reports to Claude (`wAC:pN`) only on merge, release, a user decision, or a block longer than 1 hour.

Goal: a standalone Security audit page with every sub2api audit capability plus B1–B7, built only on new-api's existing audit and raw-log data, consistent with the site UI.
