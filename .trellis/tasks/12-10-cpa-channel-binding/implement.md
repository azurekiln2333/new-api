# Implement — CPA channel binding (one Pi, after child 3 merges)

Worktree: `E:/MyNewProjects/Temp/new-api-cpa-binding-<YYYYMMDD>`, branch `feat/cpa-channel-binding-<YYYYMMDD>`.
Read: `AGENTS.md`, `web/AGENTS.md`, `pi-rules.md`, the parent and children 3 and 5 `design.md` files, CPA `auth_files_fields.go`, and new-api's channel model mapping code and editor. Use a mocked CPA only. Do not wait for root between steps.

1. Model `cpa_bindings` + migration, with tests including a duplicate credential conflict. Add the tests to the DB selector.
2. Service: preview/bind/unbind with revert on partial failure, against a mocked CPA asserting the PATCH bodies. Mapping add/remove tests with pre-existing entries.
3. Controller under RootAuth. Tests for 403 and the conflict response.
4. Frontend binding card, preview dialog and force-model-prefix status, with Vitest.
5. Playwright `e2e/web/tests/cpa-binding.spec.ts` with mocked `/api/cpa/*`.

Validation: Actions, all checks green, fresh-session review, merge.

Goal: a channel can be restricted to chosen CPA credentials with one confirm action, fully reversible, without touching unrelated mappings.
Acceptance: bind sets the prefixes and the mapping; unbind reverses both; conflicts are rejected; a partial CPA failure leaves no change; existing mappings are preserved; Playwright passes.
