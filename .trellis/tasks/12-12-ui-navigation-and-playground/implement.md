# Execution and validation

## UI repair ownership (p11, 2026-12-13)

Preserve the already-pushed archive/history/ZIP implementation at 808d96890.
The remaining behavior gaps live at UI callback, saved-sidebar normalization,
role filtering and browser acceptance boundaries. Native saved changes already
wrap the toolbar create action with zero arguments, retain hidden chat policy,
and default missing Service status children to enabled; preserve those changes.

- Extend the existing conversation-list/index and sidebar-config regression
  files before completing production edits. Protect real toolbar persistence,
  project keyboard creation, policy save roundtrips and off/on recovery.
- Finish empty-role-group filtering and deterministic composer focus after
  project creation closes the mobile Sheet or desktop project menu.
- Add the eleven existing settings source keys to all seven locales directly,
  following this task's approved authoring path; restore the protected footer
  key's original Unicode-escape spelling without changing its value.
- Repair only this feature's browser spec: real model fixture and cleanup,
  composer-scoped Search, keyboard Tab/Enter/Space, project ownership/reload,
  and saved-policy/off-on acceptance. No N1 usage-log changes, global/default
  Playground setting changes, archive parser/storage rewrites or backend edits.
- N2/C1 follow-up: retain both the data-level fingerprint role guard and the
  post-role empty-group filter. Add explicit-false Service status off/on and
  project-menu final-focus regressions in the existing suites. The browser spec
  owns an API-created channel/model, uses composer-scoped Search, and exercises
  the actual file chooser and Tab/Enter/Space creation paths before reload.
- The second approved queue is PR #125's screenshot-only repair in
  `new-api-ui-codes-consistency-20261212`: only its code-consistency Playwright
  spec changes, waiting on painted ancestor opacity and finite animations;
  production animation, clock semantics and behavioral assertions stay intact.
- Source freeze records B1–B6/N2/C1 repairs in the existing UI/test files and
  eight real-backend Chromium scenarios. Service status recovery covers legacy
  off plus both canonical explicit-false children. Project-menu closing skips
  trigger focus only after New chat; the mobile Sheet uses its finalFocus
  callback, with four host/action focus regressions and no close-animation race.
- Read-only locale check: all eleven settings keys exist in each of seven
  locales, and each protected footer attribution line matches HEAD byte-for-byte.
  Root still owns locale sync/ordering and formatter execution.
- No local runtime verification, formatter, install or Git writes. Root
  runs the minimal selectors and hosted browsers; p13 independently reviews
  the final source. Source-ready is not a test-pass claim.

- [x] Read approved PRD, P11 archive/state research and final independent review.
- [x] Preserve S1–S3 and P1–P4 existing implementation and component reuse.
- [x] Repair ZIP complete-size, local-header and exact manifest-member validation.
- [x] Add owner/session/generation cancellation and pending-save failure guard.
- [x] Preserve accepted import histories and inert configuration provenance.
- [x] Extend archive/session regression suites and real-browser P1–P4 scenarios.
- [x] Preserve locale generator patch externally and remove only this feature's hunk.
- [x] First archive/session wrapper completed: PID 83652, rc 0, 1685-file
      typecheck and 34/34 tests; gotmp/artifacts/node_modules/dist all clear.
- [ ] Root runs approved single-slot web wrapper with focused archive/session,
      state/conversation, parameter and sidebar suites; typecheck is included.
- [ ] Root runs changed-file lint and hosted 1440/375 light/dark Playwright.
- [ ] Independent final diff review, PR CI, merge and release tracking by root.

Suggested first local selector group:
src/features/playground/lib/conversation/__tests__/session-archive.test.ts
src/features/playground/__tests__/session-export.test.tsx

No local validation was run by this implementer while other teams owned the
single verification slot. Root owns commits/pushes; no readiness claim substitutes
for actual named test results. N1 verification follows p18's PR #114.
