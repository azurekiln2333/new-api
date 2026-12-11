# Security audit center design

## Approved boundary

The fourth team implements A1–A6 and B1–B7 from the existing approved PRD. The authoritative event store remains `audit_logs`; original request bodies remain in the existing raw-request store and are linked by request identity. No second event store or request-body copy is introduced. Existing audit routes and authentication behavior remain compatible.

## Integration boundaries

- Core (p15): additive audit fields, automatic mutating administrator-request coverage, deduplication with explicit writers, field sanitization, and stable-key HMAC chain verification. The chain contract must cover concurrent instances, legacy rows, intentional retention and clears.
- API (p16): existing-store queries, pagination and filtering, authorized details and raw-request projection, settings differences, root-only fresh-verification clear/export/retention, and clear tombstones. This branch starts on the core branch.
- Events (p17): overview and event/anomaly query projections over existing records, plus missing authentication and sensitive-operation events. Anomalies link to real evidence and expose actual observation coverage.
- UI (p18): the six security-audit tabs and sidebar entry, reuse of existing table/chart/filter/details/verification components, the old audit-page link, seven generated locales, Vitest and real-backend Playwright.

p16 and p17 publish the agreed endpoint and response contracts to p18 before UI integration. Shared audit writer and chain changes belong to p15; each additional slice uses dedicated files where consistent with project conventions. Root resolves integration hunks without replacing another slice's behavior.

## Authorization and sensitive data

Read access uses existing `authz.AuditRead`. Clear, export and retention require root authorization and the existing fresh, scoped, single-use security verification mechanism. No usable password, code, cookie, session identifier, token or key is stored or returned through audit fields. Historical audit values and linked raw details are also sanitized on projection. Existing raw-log authorization and surviving-reference checks remain enforced.

## Delivery and validation

All product execution, formatting, locale generation, database checks and browser checks run in GitHub Actions. Root pushes test commits first and records the actual failing assertions, then pushes implementation. Each of the four PRs receives a fresh Pi session reviewing bugs only. Required real SQLite, MySQL and PostgreSQL checks include fresh and released-schema upgrade migrations, repeated startup and preservation checks. UI browser coverage includes all tabs, filters, details, verification, clear and export at 1440 and 375 widths in both themes.

Merge order is core → API → events → UI. Root verifies every PR check and the fork release workflow for the merged source. Rollback preserves the additive schema and existing records; disabling a new route does not delete audit evidence or raw content.
