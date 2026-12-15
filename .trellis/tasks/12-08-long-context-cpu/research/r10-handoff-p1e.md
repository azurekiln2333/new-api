# R10 handoff — wAC:p1E → next session (2026-12-12)

Worktree: `E:/MyNewProjects/Temp/new-api-perf-rawlog-dedup-20261212`
Branch: `perf/raw-log-session-dedup-20261212` @ `e266e28b6` (PR #118)
Base for review: `417b5e514`

All product execution is **GitHub Actions only**. Nothing here was built or
tested locally — there is no Go toolchain on this machine. Do not claim a build
or a green run; cite the Actions job.

---

## 1. What CI actually said (PR #118, run 48883483045)

| Step | Result |
|---|---|
| Vet root / relaykit / tokenkit | success |
| Build root / relaykit / tokenkit | success |
| Test root, relaykit, tokenkit modules | success |
| Frontend typecheck, test, build | success |
| **Changed Go formatting** | **failure** |
| Long-context benchmark | queued at the time of reading |
| Relay policy / request logs / DB integration | in progress at the time of reading |
| End-to-end (Playwright) | in progress at the time of reading |

The only observed failure was gofmt on `model/long_context_benchmark_test.go`,
which is **root-owned** and must not be edited by p1E. Build + vet + test passing
is the real evidence that the two product slices compile.

## 2. RELEASED slices — exact file lists

### Slice A — shared message scan (R9 + R10), no `model` dependency

```
common/request_message_scan.go        (new)
common/request_message_scan_test.go   (new)
common/body_storage.go                (modified: snapshotID on both storages, nextBodySnapshotID)
common/gin.go                         (modified: SetBodyStorage, installBodyStorage, CleanupBodyStorage)
common/request_content.go             (modified: prime scan after kept projection, ReleaseRequestContentRaw, captureJSONRequestContent / finishRequestContentProjection)
common/request_content_raw.go         (new)
msgscan/msgscan.go                    (restored from root commit bec63d042, unmodified)
msgscan/msgscan_test.go               (restored from root commit bec63d042, unmodified)
```

R9 imports only `common.GetRequestMessageScan` and `BodySnapshotIdentity`. It does
not import `model`.

### Slice B — R10 store, binding, GC

```
model/log_request_blob.go             (new)
model/log_request_session.go          (new)
model/log_request_session_test.go     (new)
model/log_request_detail.go           (modified: additive columns, getAuthorizedRequestContentRun)
```

### Not mine

```
model/long_context_benchmark_test.go  root-owned, do not edit
.github/workflows/long-context-performance.yml  root-owned, do not edit
service/requests_response_binding.go  root-owned
relay/channel/openai/relay_responses.go, relay/responses_websocket.go,
service/responses_usage_test.go       root-owned response hook
```

## 3. Defects fixed this session

Scan cache (`common/request_message_scan.go`):

1. `matches(nil)` previously returned true for *any* storage-backed entry, so a
   replaced body could be served the previous body's spans. It now compares the
   installed storage's `SnapshotID`.
2. Passing the installed storage's own backing array created a second cache entry
   and rescanned identical bytes. It now reuses the storage entry via `ownsBody`.
3. A non-`ReaderAt` body was read whole with `io.ReadAll`. It is now refused with
   `errMessageScanSource` instead of materializing a multi-megabyte body.

Store/session (`model/`):

4. `linkRequestResponseID` and `errRequestContentBinding` were referenced but
   never defined.
5. `turn_seq` was inserted at 1 and then incremented, so the first turn was 2.
6. `RecoverPendingRequestResponseIDs` looked a manifest up by `request_id`, which
   is not unique, so it could bind a response to another attempt or tenant. It now
   looks up by `ref` and verifies the tenant.
7. Prefix inference selected candidates by recency with `LIMIT 64`, so a unique
   match outside that page was missed. It now filters by indexed `prefix_digest`
   and treats a full page as ambiguous.
8. Capacity summed only manifests, whose `stored_bytes` excludes chunks, so
   capacity could never see the payload. It now adds `log_request_blobs`, including
   chunks inside the orphan grace window.
9. ClickHouse dedup inserted on every hit. It now counts first and inserts only
   when absent.
10. ClickHouse GC issued `mutations_sync = 0`, which can delete a chunk a new
    manifest just linked. It now rechecks refs and deletes synchronously.
11. A ClickHouse upgrade never added columns, because `CREATE TABLE IF NOT EXISTS`
    does not alter an existing table. Added an idempotent `ADD COLUMN IF NOT
    EXISTS` set.
12. `OpenLogRequestRaw` / `WriteLogRequestRaw` authorized via
    `GetLogRequestDetail`, which reconstructs the whole payload, then
    reconstructed it again. They now authorize from metadata only through
    `getAuthorizedRequestContentRun`.

## 4. Still WIP — do not describe as delivered

- Async writer wiring and its bounded queue (count + byte caps, drop marker).
- Session HTTP reads in the controller.
- Three-database evidence: SQLite / MySQL / PostgreSQL × fresh + upgrade-twice,
  plus the independent log DB and ClickHouse.
- `msgscan` is present only because it was restored into this worktree from
  `bec63d042`; it is not part of this branch's own commits until root
  cherry-picks it.

## 5. Next-session reading list (read-only)

1. PR #118 full diff, in this order: `common/request_message_scan.go`,
   `common/request_content_raw.go`, `common/body_storage.go`, `common/gin.go`,
   `common/request_content.go`, then `model/log_request_blob.go`,
   `model/log_request_session.go`, `model/log_request_detail.go`.
2. `research/r10-interface-freeze.md` — the frozen contract, including the
   corrected capacity model, the `Tx`-variant composition surface, and the scan
   cache invariants.
3. Review focus, per root's instruction:
   - **Go/JS equivalence** — the task-plugin path must derive the same quantities
     as the Go path; look for any place a JS plugin and `model/` compute a
     different billable or span value from the same body.
   - **observe privacy** — no payload, prompt, summary, finding or model text in
     any observation row, log line or audit event. Only ids, digests, sizes,
     statuses and timestamps.
   - **cache invalidation** — every path that replaces or closes a body storage
     must drop the scan; `SetBodyStorage` and `CleanupBodyStorage` are the only
     sanctioned mutations.

## 6. Hard constraints for the next session

- Do not edit the four root-owned response-hook files or the benchmark/workflow.
- Do not edit `msgscan`; consume it.
- Git is read-only from this role: never commit or push; root commits.
- Every product run happens in Actions.
- Multi-person worktree: never revert another role's changes.
