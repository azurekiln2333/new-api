# Implement — CPA credentials (one Pi, one worktree, one PR)

Worktree: `E:/MyNewProjects/Temp/new-api-cpa-credentials-<YYYYMMDD>`, branch `feat/cpa-credentials-<YYYYMMDD>`. The backend (steps 1–4) can start in parallel with child 1 once `common/secret_box.go` exists: base on child 1's branch and rebase after it merges. The frontend (step 5) mounts in child 1's Accounts page.

Read first: `AGENTS.md`, `web/AGENTS.md`, `pi-rules.md`, the parent and this task's `prd.md`/`design.md`, and child 1's `design.md`. Read CPA's `internal/api/handlers/management/handler.go:340-480`, `auth_files.go:680-770` and `api_tools.go:30-200`. Read new-api's `controller/option.go` and `model/option.go`.

Never ask for or use the real CPA key. Tests use a fake key and an `httptest` CPA. Do not wait for root between steps. Report RELEASED per step and continue.

## Steps

1. **Settings storage.** Sealed key, the dedicated writer, and GetOptions projection (`key_configured` only). Tests: the key never appears in GetOptions, in the response, or in captured SQL/log output; empty keeps, clear removes.
2. **Client.** `service/cpa_client.go` covering list parse, Claude usage through api-call (assert the exact request body and the `$TOKEN$` header), Codex usage, a 401 trip of the circuit that blocks further calls, and network error classes.
3. **Cache + single-flight.** Tests: two concurrent list requests make one upstream call; the TTL is honoured.
4. **Controller + routes.** `controller/cpa.go` under RootAuth. Tests in one file: 403 for non-root, settings round trip, credentials and usage endpoints against the mocked CPA.
5. **Frontend.** The source switch on Accounts, the CPA table, the settings card (write-only key, test connection) and locales through the generator. Vitest for states: ok, auth failed, network error.
6. **Playwright.** `e2e/web/tests/cpa-credentials.spec.ts` with route-mocked `/api/cpa/*`: save settings (masked afterwards), list, usage bars, auth-failed banner. Runs at 1440/375 in both themes.

## Validation, review, merge

Actions only: all required checks green, then a fresh-session Pi review (bugs only), fix, green, merge.

## Goal and acceptance

Goal: root sees CPA credentials and their Claude 5h/7d usage on the Accounts page without installing anything on CPA, and the key never leaves the server.
Acceptance: the mocked CPA list and usage render. 401/403 stops polling and shows the banner. The key appears in no response, log or fixture (tests). A non-root user gets 403. Playwright passes.
