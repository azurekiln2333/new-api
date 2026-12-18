# Design — request-content write timeout and fallback diagnostic

## Behavior gap

`writeProtectedRequestContent` bounds its multi-statement SQL sequence to 2 seconds although one production PostgreSQL statement can take 300–1300 ms. An ordinary log write proceeds after the detail transaction fails, but `WithLogRequestDetail` discards the cause, leaving fallback rows with failed storage metadata and no diagnostic. The panel currently renders positive `captured_bytes` without considering `storage_failed`.

## Boundaries

- Backend production: `model/log_request_detail.go` only. Retain `requestContentStore(... Logger: logger.Discard)` and make the two requested timeout constants 10 seconds / 15 seconds.
- Backend regression: extend `model/log_format_test.go`, using the existing SQLite store fixtures and GORM callbacks to induce sanitized SQL/deadline errors without timing tests or external services. Include failure on the second independent-store protection read and on the Raw-path DB clock Row query.
- Frontend production: `web/src/features/usage-logs/components/dialogs/request-content-panel.tsx` only.
- Frontend regression: extend `web/src/features/usage-logs/components/__tests__/request-content-viewer.test.tsx` and add an E2E assertion in `e2e/web/tests/usage-logs.spec.ts` for the real usage-log details panel.
- Server log localization: add only the fixed diagnostic format to `common/log_text.zh-CN.json`.

## Diagnostic design

`writeProtectedRequestContent` returns its fixed internal operation stage along with its existing attempted/error results. Stages are closed code-owned labels for validation, primary reservation, remote detail/link preparation and the final link transaction. `WithLogRequestDetail` emits one error diagnostic only when the protected operation was not attempted and failed, immediately before preserving the existing ordinary-log fallback.

The diagnostic is constructed only from: an opaque format-validated `ref` (or fixed `invalid` sentinel), a boolean `same_store`, the returned fixed stage, and an error kind selected from a closed set (`deadline_exceeded`, `context_canceled`, `operation_pending`, `storage_error`, `sql_error`). Never interpolate the error value. Keep all protected/fallback GORM sessions on `logger.Discard`.

When verifying a separate-store pending operation, a lock-query error must be returned intact for safe category classification; `operation_pending` is reserved for a successful lock read whose holder/generation/phase differs. The request-content DB-clock helper keeps its existing fixed `request content binding is unavailable` error text while allowing `errors.Is` to identify context deadlines/cancellation. Other SQL failures remain the same generic binding error.

## Frontend design

Keep the current size badge behavior for every status except `storage_failed`: render it only when `capturedBytes > 0 && status !== 'storage_failed'`. This is a display-only correction; request retrieval and the captured-byte metadata contract do not change.

## Out of scope

No database schema/query changes, retention changes, raw-content asynchronous writer changes, UI behavior beyond the size badge, authentication changes, generated frontend translations, or work in the existing `t8-ops-cpu-logs` tree. The E2E regression is part of the changed behavior but is not run locally under the local verification constraints. Do not modify `add-missing-keys.mjs`.
