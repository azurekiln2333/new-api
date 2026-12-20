# P0: Fix request-content write timeout and storage diagnostics

## Goal

Prevent routine PostgreSQL latency from exhausting the request-content detail write budget, make protected-write fallback failures diagnosable without disclosing query/request data, and keep the UI truthful when prompt storage failed.

## Requirements

1. In `model/log_request_detail.go`, raise `requestContentWriteTimeout` from 2 seconds to 10 seconds and `requestContentReadTimeout` from 5 seconds to 15 seconds. Keep the existing raw drop timeout at 10 seconds and preserve the scoped GORM `logger.Discard` behavior.
2. When `WithLogRequestDetail` falls back to writing the ordinary log because `writeProtectedRequestContent` failed, emit exactly one diagnostic error record. The diagnostic may contain only the safe opaque ref, same-store boolean, fixed operation stage, and a closed error category such as `deadline_exceeded` or `sql_error`. Never log the raw error, SQL, bound parameters, request ID, or request body. Leave DB loggers discarded.
3. In `RequestContentPanel`, do not show the “{{size}} stored” badge when the effective status is `storage_failed`. Preserve it for successful recorded/truncated content and all existing non-failure semantics.
4. Add compact regression coverage in the existing Go model test file and existing frontend request-content test file, including redaction/category and failed-vs-success display behavior. The focused browser E2E regression is in `e2e/web/tests/usage-logs.spec.ts`; its execution is a hosted-CI gate.
5. Preserve timeout/cancellation classification through request-content binding errors. Distinguish a failed protection-row query from a successfully read row whose operation holder mismatches; only the latter is `operation_pending`. Cover a deadline on the second independent-store lock read and on the database-time query used to enqueue Raw work.
6. Create the v2 external handoff note at `E:\MyNewProjects\Temp\new-api-key-routing-notes-20261206\handoff-20261217-raw-content-timeout-fix-v2.md`, with final line exactly `STATUS: DONE` after implementation and the allowed focused test.

## Constraints

- Work only in `E:\MyNewProjects\Temp\new-api-fix-raw-content-timeout-20261217`, created from `origin/main` on `fix/raw-content-write-timeout-20261217`.
- The timeout-classification repair may update `model/log_request_session.go` to retain deadline/cancellation identity behind its existing fixed binding-error message; do not expose the underlying database error.
- Do not touch the separate `t8-ops-cpu-logs` worktree.
- Do not modify `web/scripts/add-missing-keys.mjs` or any translation generator.
- Do not run full builds or test suites. The specifically authorized single Go command is `go test -count=1 ./model -run "^TestWithLogRequestDetail..."`; use the repository verification wrapper if local Go verification runs.
- Keep the patch within `model/log_request_detail.go`, `model/log_format_test.go`, the request-content panel and its test, plus necessary log-text translation, a focused usage-logs E2E test, and Trellis records. No database schema changes.

## Acceptance criteria

- The two request-content deadlines are 10s and 15s, while `requestContentDropTimeout` remains 10s.
- The fallback diagnostic is emitted once and contains only allowlisted fields/categories; a failure reason containing secret markers and request payload markers is absent from captured output. Tests cover `deadline_exceeded` and `sql_error`, including an independent-store verification-lock timeout and a Raw database-time timeout; the former is not mislabeled `operation_pending`.
- Tests assert `storage_failed` with positive captured bytes has no stored-size badge, while recorded/truncated statuses continue to show it.
- The authorized focused Go test passes; focused frontend verification is run within the local test policy, or its exact blocker is reported.
- The requested v2 handoff exists and its final line is exactly `STATUS: DONE`; it must explicitly keep hosted E2E as a merge/release gate and make no browser-release claim. Worktree remains isolated from all other task worktrees.
