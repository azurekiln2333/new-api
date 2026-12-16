# Research: PR20 remaining hosted integration failures

## Follow-up: run 46711111951

The backend job `142870523077` tested merge
`021e35a60488f63cf261f462928e6668189bc81f` for head
`7781d774cd77bb65807ce312b84428b8cfdf2777`. Artifact `15523417009`
contains the full `backend-tests.log`. Its only failed test is
`TestOaiStreamHandlerValidatesOutboundEnvelopes/marked_response_failure_with_empty_object`:
an already-present root `error:{}` on `response.failed` survived projection.
The existing handler assertions require the fixed public error code/message.
The root package failure stopped the command before relaykit/tokenkit tests.

The exact two-file correction in `service/error.go` and its existing test suite
marks a present non-null root error, including an empty object, while preserving
absent/null root fields on nested-only or no-detail failures. Independent source
review accepted this correction; the actual-handler regression stays unchanged.
No local executable validation ran. A new exact-head hosted result is required.

The frontend job `142870522979` passed build, typecheck, formatting, both lint
steps and its test suite on this head. The integration job was still running
when this follow-up was recorded; the earlier monitor timeout remains separately
tracked below.

- Query: Determine whether the failed integration steps in CI 46695003560 are the already-corrected Responses root-error shape regression or independent failures.
- Scope: Internal; hosted evidence reads and bounded integration-tree source reads. Product source was read only in `D:/My2KProjects/new-api-channel-integration-20261128`.
- Date: 2026-12-02 (Asia/Shanghai)
- Job: 142812443727, repository `azurekiln2333/new-api`.
- PR head: `9b34bab3760409eba171475771ca3113d922d261`.
- Tested merge: `c1b97d79064246e531f48cb5d4c2379331d2e6c1`.

## Findings

### Independent failure: SQLite request-error-monitor grouping timeout

Step 29, `Verify hosted durable usage source, reader, backfill, and retention evidence`, contains an independent failure, unrelated to the Responses error envelope.

Evidence is artifact ID `15517062246`, named `usage-statistics-tests-c1b97d79064246e531f48cb5d4c2379331d2e6c1`, entry `error-monitor.jsonl`. Its complete JSONL was processed in memory. Matching exact JSON `Action == "fail"` across the artifact identified only this leaf and its parent/package failures:

```text
TestRequestErrorMonitorDatabaseMatrix/sqlite/strict_capacity_concurrent_nodes_and_oldest_eviction
```

At `model/request_error_monitor_test.go:390`, `require.NoError` received:

```text
request error monitor groups transaction: request error monitor group dimensions context: context deadline exceeded
```

The leaf elapsed 58.16 seconds and failed at approximately `2026-12-01T17:14:36.767Z`. The artifact recorded SQLite version `3.50.4`. The leaf duration includes fixture preparation and mutations; it is not a measurement of the grouping query alone.

Before the failing call, the fixture's concurrent same-occurrence replay and distinct-attempt inserts completed. Its retained-capacity, oldest-row eviction, retained-count and discarded-total checks did not produce failures. The first fatal error is the production group read. The subsequent assertions requiring two groups and unchanged occurrence totals therefore did not execute.

Current integration-tree source explains the error location, but does not establish the underlying performance cause:

- `model/request_error_monitor.go:23` sets the physical capacity to 50,000 occurrences.
- `model/request_error_monitor.go:28` sets the query timeout to five seconds.
- `model/request_error_monitor.go:509` creates that timeout for the full grouping transaction, including lock, aggregate/cursor work, and labels.
- `model/request_error_monitor.go:536` groups occurrences by fingerprint, channel and exact model identity, ordering by first ID.
- `model/request_error_monitor.go:544` iterates its cursor; the explicit context check at line 545 produces the observed `group dimensions context` error at line 546.
- `model/request_error_monitor_test.go:304` starts the exact-capacity regression; lines 309–319 seed 50,000 rows. Lines 340–388 exercise replay/concurrency and eviction. Lines 389–411 read and verify grouped results.
- `.github/workflows/ci.yml:738` invokes this matrix with `-race`.

This is an observed failure of a production grouping read under the real capacity fixture. It is not established to be a harmless fixture flake, database-compatibility failure, deadlock, or data race. Hosted evidence and this bounded source read do not distinguish query cost from instrumentation/runner overhead or other causes. Assign a focused investigation and rerun the full database selector against the corrected exact SHA. Do not treat removing the capacity assertion or increasing a timeout alone as demonstrated correctness.

### Other failed steps and relationship to the Responses correction

The job API reported four failed steps:

| Step | Name | Evidence and classification |
| --- | --- | --- |
| 9 | Verify database contracts, channel settings and relay policies | Root already identified the nested-only/no-detail `response.failed` sanitizer shape regression and reported local correction commit `04c663174`. This research does not independently validate that commit. |
| 29 | Verify hosted durable usage source, reader, backfill, and retention evidence | Distinct SQLite grouping timeout above. Complete statistics-artifact exact failure-action extraction found no other failed leaf in that artifact. |
| 50 | Check admission, waiting, streaming and timeout races | Retrieved job-log excerpt at about 17:25:57Z fails `TestOaiResponsesStreamHandlerKeepsPostCommitFailureInStream`: expected a nested response error only, actual output added a root `error` with `upstream_unavailable`. This visible failure matches the known shape regression. |
| 51 | Check attachment admission, spool lifetime and safe error delivery races | Retrieved job-log excerpt at about 17:26:43Z fails `TestResponsesStreamOutcomesPreserveAccounting/websocket/failed-null-fixed`, `websocket/failed-missing-fixed`, `websocket/failed-actual-usage`, and `websocket/failed-estimated-output`, with the same unwanted root-error addition. Other shown websocket and HTTP-SSE cases passed, which is not a full-step pass. |

For step 51, the workflow runs separate shell commands in order. The failing controller command is `.github/workflows/ci.yml:986`; the following request-plugin and router commands are lines 987–988. Because the step stops on the controller failure, their presence in the printed script does not prove they executed. They must be included in the next hosted run.

No race-detector diagnostic was observed in the inspected excerpts. A complete failure-title/race scan of the entire job log was not finished, so this report does not assert that steps 50–51 contain no additional failure.

## Files found and code patterns

- `model/request_error_monitor.go`: durable compact error occurrence storage and group reader; fixed timeout, transaction, single dimension aggregate and bounded summaries are detailed above.
- `model/request_error_monitor_test.go`: real SQLite/MySQL/PostgreSQL matrix; SQLite uses a temporary WAL database with a 30-second busy timeout and two independently opened handles (`:36–88`); exact-capacity concurrency and grouping fixture (`:304–411`).
- `.github/workflows/ci.yml`: hosted statistics artifact production (`:697–738`) and separate race gates (`:971–988`).
- Existing root-owned evidence at `D:/AppData/Local/Temp/new-api-ci46695003560/` includes backend/database integration logs and hosted format patches. No new TEMP evidence was written by this research.

## External references and versions

- GitHub Actions job and artifact API responses for the exact run/job/artifact identified above; they were read with `gh api` and in-memory archive processing.
- SQLite `3.50.4` is the version recorded by the failing hosted fixture.
- No external package documentation or unsupported upstream version inference was required for this bounded triage.

## Related specs

- `.trellis/workflow.md`: research/source review is separate from completed validation and final acceptance.
- `.trellis/spec/backend/index.md`: backend guidance entry point.
- `.trellis/spec/backend/quality-guidelines.md`: meaningful behavior regressions and validation evidence.
- `.trellis/spec/backend/logging-guidelines.md`: safe logging and monitoring contracts.
- `.trellis/spec/backend/usage-statistics-foundation.md`: durable statistical evidence and retained-source verification boundaries.

## Caveats / Not Found

- No code or spec was edited. This report is the only repository write. No Git operation, local test/build/format/lint/typecheck/DB/probe, browser action, installation, production action, or E: access occurred.
- Hosted failure evidence belongs to the tested merge SHA above. Source pointers describe the current integration-tree readback and must not be mistaken for proof that a later correction passed hosted validation.
- A first full job-log request through `gh run view` failed with `unexpected EOF`. A job-log API request subsequently produced the excerpts described above, but broad output was truncated. A final concise full-log extraction request stalled and was cancelled; its absence is explicitly retained as a limitation.
- No root cause or fix is claimed for the SQLite timeout. No corrected commit is claimed tested by this research.
- This research does not certify release readiness, production log deletion, repository migration, branch merge completeness, or safe deletion of any worktree.
