# Implement — account store (one Pi, one worktree, one PR)

Worktree: `E:/MyNewProjects/Temp/new-api-account-store-<YYYYMMDD>`, branch `feat/account-store-<YYYYMMDD>` from current `origin/main`.
Read first: `AGENTS.md`, `web/AGENTS.md`, `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/pi-rules.md`, the parent `prd.md`, this task's `prd.md` and `design.md`, and the research file. Read the sub2api sources named in the design in full: `backend/ent/schema/account.go`, `internal/domain/constants.go`, `internal/handler/admin/account_data.go`, `internal/handler/admin/account_handler.go`, `internal/repository/claude_usage_service.go`, `internal/service/openai_quota_service.go`, `frontend/src/views/admin/AccountsView.vue`, and `frontend/src/components/account/*`. Also read new-api's `web/src/features/redemption-codes/`, `controller/codex_usage.go` and `service/codex_oauth.go`.

Do not stop to wait for root between steps. Write each step's tests and implementation, then report RELEASED to root with paths and SHA256 values, and continue to the next step. Root orders the commits (tests first, then implementation).

## Steps

1. **Secret box.** `common/secret_box.go` + `common/secret_box_test.go`: round trip, wrong purpose or row fails, tampered ciphertext fails, missing stable secret returns the specific error.
2. **Model + migration.** `model/account.go` with AutoMigrate registration and CRUD helpers (list with filters and pagination, batch operations). Tests go in one new `model/account_test.go`: create/list/filter/soft delete, credentials stored sealed (the raw DB value starts with `v1:`), and code defaults applied. Add the test names to the CI three-database selector in `.github/workflows/ci.yml`, the same way existing DB tests are listed.
3. **Import/export service.** `service/account_data.go` carries the LGPL notice and ports sub2api import/export. Tests use a synthetic sub2api file with 2 proxies and 3 accounts: one with a proxy_key, one with an unknown proxy_key and one invalid. They assert the result counts and the error entries, and that export→import round-trips every field.
4. **Usage fetch.** `service/account_usage.go`. Claude usage goes to a mocked `httptest` server. For Codex, reuse the extracted wham builder, and `controller/codex_usage.go` behaviour must stay identical (existing tests stay green). Tests cover success, 401 → `auth`, timeout, and a stored snapshot.
5. **Controller + routes.** `controller/account.go` and routes under RootAuth. Tests go in one new `controller/account_test.go`: a non-root user gets 403, masked credentials appear in every response, a blank credential on update keeps the stored value, import/export endpoints work, and no credential appears in captured logs.
6. **Frontend.** `web/src/features/accounts/**`, the route, the sidebar item (root only) and locale keys through the generator. Vitest covers the table, drawer (write-only credential behaviour), import result dialog and usage cell states.
7. **Playwright.** `e2e/web/tests/accounts.spec.ts`: create, edit, delete, import the synthetic file, export, and usage rendering. Usage uses a route-mocked `/api/account/:id/usage` response, because CI has no real tokens. It runs at 1440 and 375, light and dark.

## Validation (GitHub Actions only)

Required checks: backend (vet/build/test), frontend (typecheck/test/build), relay/DB integration on SQLite, MySQL and PostgreSQL including the released-version upgrade probe, Playwright, and locales. Run migration twice to show it is idempotent, which the existing CI migration probe covers. Existing channel/Codex usage tests stay green.

## Review gate

After the PR is green, a fresh Pi session reviews the whole repo plus the PR diff, reporting bugs only as file:line. Fix, re-run CI, then merge.

## Goal and acceptance

Goal: root can store Claude/Codex OAuth accounts in new-api, import a sub2api export file, export it back, and see each account's 5h/7d (Claude) or primary/secondary (Codex) usage on one page. Nothing else changes.
Acceptance: all checks above are green. The Playwright spec passes at 1440 and 375 in both themes. A non-root user gets 403 on every `/api/account` route. No credential value appears in any non-export response or in logs (asserted by tests). Existing channel and Codex usage tests pass unchanged.
