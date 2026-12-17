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

## Approved Team 7 continuation — 2026-12-17

The user pre-authorized continuing this task in `E:/MyNewProjects/Temp/new-api-feat-t7-cpa-pool-20261217` (baseline `8c72298c4`) without another task-consent prompt. The immediate deliverable is display metadata and account/CPA list management, not another account-pool scheduler.

- Add local and CPA-source-isolated `pinned`, `hidden`, `group_name`, and `tags`; default old rows to visible/unpinned/empty metadata.
- Provide sparse single/batch metadata patches, combined service-side filtering/order/paging, and group choices. Preserve explicit false and empty clears; reject missing/invalid batch members atomically.
- Preserve RootAuth and DisableCache, existing credential masking, CPA auth lockout/cache gates, import/export, and unrelated account settings. Hidden/pinned affect management display only, never relay eligibility.
- Keep one existing `priority` (create default 50, explicit 0 retained). Team 4 p3Q exclusively owns the new scheduling `weight`, quota policies and account-pool relay; Team 7 p49 owns accounts UI, seven languages and Playwright. `team7-account-contract.md` alongside pi-rules is the exact cross-team wire contract.
- Acceptance includes local + two CPA sources with the same filename/auth_index; global pin ordering before pagination; combined filters and correct totals; metadata-first/scheduler-first/concurrent different-field writes retaining credentials, bindings, priority/weight and quota state; sparse false/empty list clears; root-only no-store denials. Integrated CI runs the real three-engine migration and cross-tree scheduler/UI tests. Source delivery is not CI success.

## Approved Team 7 continuation — 2026-12-17

- The T7 worktree is based on `8c72298c4`; only make changes in this account-management worktree.
- `model.Account.Priority` is already implemented and remains scheduler-owned (create default 50; explicit zero retained). p3Q owns any new `weight` and runtime scheduling changes. p46 owns only metadata/query/CPA-source extension; p49 owns the account UI, seven locales and Playwright.
- Exact sparse API, identifiers and request/response examples are in `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/team7-account-contract.md`.
- Metadata fields: `pinned`, `hidden`, one `group_name`, `tags`. CPA local metadata identity is `(source_id, auth_index)`. Missing old metadata defaults visible and unpinned. Metadata patch writes only fields supplied; explicit `false`, empty `group_name`, and `tags: []` clear values. Hidden affects display only.
- Regression scope: combined local+CPA filter/count/sort/page behavior; multiple CPA sources with same auth_index don't share metadata; atomic batch failures; metadata-first/scheduler-first and concurrent different-field edits preserve priority/weight, bindings, credentials and quota/cooldown state. All account/CPA management stays RootAuth + DisableCache. Integrated CI owns actual SQLite/MySQL/PostgreSQL, frontend, seven-language and Playwright gates.

## Acceptance

- [ ] Legacy account CRUD/import/export and redaction remain unchanged.
- [ ] Existing and new additive metadata schema migrates twice on fresh and representative upgraded SQLite, MySQL, and PostgreSQL databases; exact engine versions and hosted results are recorded.
- [ ] A synthetic sub2api export imports with every field preserved; export → import round-trips.
- [ ] Usage for Claude and Codex renders from mocked upstream responses; upstream failure remains visible and does not become zero usage.
- [ ] Credentials are masked in every non-export response and absent from logs (tests).
- [ ] Combined local/CPA list filtering, paging, ordering, source-scoped metadata, sparse batch updates and old-row defaults satisfy `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/team7-account-contract.md`.
- [ ] Metadata-first, scheduler-first and concurrent different-field writes preserve priority/weight, quota/cooldown, binding/proxy state and credentials; `priority=0`, false and empty values remain explicit; hidden metadata leaves routing eligibility unchanged.
- [ ] Existing pages, channels and relay remain unchanged. p49 owns UI, seven locales and real Playwright; p3Q owns weight/runtime selection. These cross-tree checks are pending integrated CI, not claimed by this backend task alone.
