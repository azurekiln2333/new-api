# Implementation plan and handoff gates

1. Keep integration task active; start child R71, inspect exact historical target commits against released main, and transplant only relevant source/tests. Ensure API/UI status reporting is connected and Root-only. Add seven locale translations only via the approved helper script (never edit the helper itself), then remove any temporary helper invocation input if used.
2. Review R71 call paths, error behavior and regressions. Check source changes for protected secrets, retain existing DNS/display behavior, and verify branch diff scope.
3. Start child R69. Transplant focused source/tests. Trace prompt estimate -> `PreConsumeBilling` -> response forwarding -> final `PostWssConsumeQuota` -> `SettleBilling`/refund; preserve accurate cumulative usage and avoid duplicate reservations/charges. Confirm media source semantics before subtraction.
4. Review changed sources and tests fully. Run no local tests or builds. Run only `git status --short --branch` and `git diff --check`; use `git diff --stat`/scoped diff review as needed.
5. Write the external handoff to `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/handoff-20261217-r71-r69.md`, include exact changed files, behavior, source branch/commits, diff evidence, commands, explicit no-local-test statement and hosted checks for Codex/main coordinator. Last line must be `STATUS: DONE` only once these source/diff gates are satisfied.

## Shared CI gate, owned by main coordinator

Run integrated backend focused tests and full required GitHub Actions checks after Codex review. Billing safety regressions must be validated on all three real databases and real Redis whenever the affected path is exercised by the shared matrix; report exact versions and named results. R71 has no schema change. Do not claim tests, database compatibility, green CI, merge, release or deployment until the corresponding evidence exists.
