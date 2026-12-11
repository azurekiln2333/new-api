# Account store and management page

Parent: `12-10-account-management` (read its prd.md first) and the local research file `E:/MyNewProjects/Temp/new-api-account-mgmt-notes-20261210/handoff-account-mgmt.md` §3.1–3.2.

## Goal

Admins manage OAuth/upstream accounts in new-api the way they did in sub2api, and see each account's plan quota usage in one place. No relay change in this child.

## Requirements

- R1. New accounts table(s) via GORM, working on SQLite/MySQL/PostgreSQL: name, notes, platform, type, credentials (encrypted at rest), extra, proxy reference (nullable; filled by child 2), concurrency, priority, rate multiplier, expiry, auto-pause on expiry, status/error fields, timestamps. Field set follows sub2api `DataAccount` (`backend/internal/handler/admin/account_data.go:27-72`).
- R2. Admin page (React, new-api components): list with search/filters/pagination, create, edit, delete, batch delete, batch clear error, batch refresh, batch update credentials, details; account test where sub2api has it. Port behaviour from `frontend/src/views/admin/AccountsView.vue` and `frontend/src/components/account/`, not code.
- R3. Import/export in sub2api's `DataPayload{type, version, exported_at, proxies[], accounts[]}` format so a sub2api export imports directly; proxies in the payload are kept for child 2 (stored or linked once child 2 lands; the design states how).
- R4. Plan usage: Claude `GET /api/oauth/usage` (headers per `claude_usage_service.go:16,56-67`) and Codex `wham/usage` (`openai_quota_service.go:27`), shown with the existing progress-bar/status style; manual refresh plus cached values; failures shown inline.
- R5. Credentials never leave the server in full: API responses mask them, logs never contain them; only root may read or change credentials (OWASP ASVS references in the design).
- R6. Navigation entry and permission model follow existing admin pages (design proposes placement; root confirms with the user).

## Acceptance

- [ ] Fresh DB and upgrade from latest release migrate cleanly twice on all three databases (CI matrix).
- [ ] A synthetic sub2api export imports with every field preserved; export → import round-trips.
- [ ] Usage for a Claude and a Codex account renders from mocked upstream responses; upstream failure shows an inline error, not a blank.
- [ ] Credentials masked in every API response and absent from logs (tests).
- [ ] Existing pages, channels and relay unchanged (regression tests); Playwright covers list/create/edit/import/export/usage at desktop and 375px, light and dark.
