# Execution

- [x] Read project/pi rules, three original PRDs, frontend/reuse/i18n specs, relevant source and tests.
- [x] Confirm branch HEAD `8c72298c4`, and merged #139 `f6069deed` is an ancestor.
- [x] Resolve ZIP-vs-JSON requirements in favor of later #139 ZIP contract.
- [x] Identify other worktree ownership and exclude conversation-list/panel/navigation E2E source changes.
- [x] Extend selector loading-to-ready test without remounting or truncating the catalog.
- [x] Add exact export selection/snapshot regression to existing suite.
- [x] Cover real citation expansion in existing message-content suite.
- [x] Add one real-app Playwright spec for long model catalog, search/citation transport and ZIP member contents / selection boundary.
- [x] Record old-task acceptance evidence and unresolved native-search capability contract.
- [x] Verify relevant seven-locale values by targeted read; no generator/source rewrite.
- [x] Run `git diff --check` (no local product test/build).
- [x] Read final diff and write external handoff for T8 Codex Review; updated chat-message-layout spec with archive container precedence.

Final source result: regression/evidence slice prepared, not final feature acceptance. Native search capability preflight remains open; all execution results are delegated to integrated Actions by user direction.

## Hosted commands for group coordinator

- Frontend focused files: `src/components/model-group-selector/__tests__/sorting.test.tsx`, `src/features/playground/__tests__/session-export.test.tsx`, `src/features/playground/components/message/__tests__/playground-message-content.test.tsx`; use the existing Actions Vitest invocation with these selectors.
- Playwright: `bunx playwright test tests/playground-suite.spec.ts` from `e2e/web`, against CI's real embedded application and isolated setup.
- Typecheck/lint and full browser/backend/three-database suites belong to integrated Actions, not this workstation.
