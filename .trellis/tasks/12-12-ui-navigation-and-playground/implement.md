# Execution and validation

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
