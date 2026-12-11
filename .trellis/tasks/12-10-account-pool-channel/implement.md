# Implement — account-pool channel (one Pi, after child 1 merges; child 2 for proxies)

Worktree: `E:/MyNewProjects/Temp/new-api-account-pool-<YYYYMMDD>`, branch `feat/account-pool-channel-<YYYYMMDD>` from main after child 1 merges. Steps 1–3 can start on child 1's branch.

Read first: `AGENTS.md`, `.agents/rules/billing.md` (in full, mandatory), `web/AGENTS.md`, `pi-rules.md`, the parent and children 1, 2 and 4 `design.md` files, and new-api's `relay/channel/codex/*`, `relay/channel/claude/*`, `service/codex_oauth.go`, `service/codex_credential_refresh.go`, `service/relay_error.go`, `model/channel_key_entry.go` (concurrency) and the relay capacity lease. From sub2api, read `internal/pkg/oauth/oauth.go`, `internal/pkg/claude/constants.go`, `internal/service/gateway_claude_oauth_body.go`, `internal/service/token_refresh_service.go`, and the gateway scheduler/selection and error-classification files.

Do not wait for root between steps. Report RELEASED per step and continue.

## Steps

1. **Extraction with unchanged behaviour.** Codex credential interface and token-exchange extraction. The existing Codex channel tests must pass unchanged, and a new test asserts identical request headers and URL for a Codex channel before and after.
2. **Selection.** `service/account_pool_select.go` with table tests for every filter, ordering, the concurrency slot, and all-busy → saturated error.
3. **Refresh.** Claude refresh port plus Codex reuse. Tests with `httptest` token endpoints cover refresh before expiry, refresh on 401, single flight (two concurrent requests → one refresh), sealed persistence, and no token in logs.
4. **Claude OAuth adaptor.** `relay/channel/accountpool/`. Tests assert the headers, betas and identity block on the upstream request, plus response/usage parsing identical to the Claude adaptor.
5. **Error handling and failover.** 429/529/401/403/5xx classification and cooldown fields. Failover tests: a 429 on account A results in a success on account B within one request, and the cooldown is visible.
6. **Channel type wiring.** Constant, adaptor registry, settings DTO (pointer + omitempty), editor validation, and frontend channel type list. A regression test checks that every other channel type's settings JSON round-trips unchanged.
7. **Frontend.** Accounts multi-select in the channel drawer for this type only, and account cooldown/reason shown on the Accounts page. Vitest coverage.
8. **Playwright.** `e2e/web/tests/account-pool-channel.spec.ts`: create an account-pool channel, bind accounts, and see the binding after reload. Runs at 1440/375.

## Validation, review, merge

Actions only: backend, frontend, the DB matrix, Playwright and locales green. Billing tests unchanged and green. Then a fresh-session Pi review (bugs only, explicitly checking billing invariants), fix, green, merge.

## Goal and acceptance

Goal: a channel relays Claude and Codex requests through bound OAuth accounts with automatic refresh, cooldown and failover. Nothing changes for other channels.
Acceptance: mocked-upstream relay works for Claude and Codex, including refresh-on-401 and failover on 429. Existing Claude/Codex channel request tests are unchanged and green. Billing tests are green with no change to pre-consume/settle/refund code. The DB matrix is green, and Playwright for binding passes.
