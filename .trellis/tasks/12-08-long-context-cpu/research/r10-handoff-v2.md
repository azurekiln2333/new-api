# R10 handoff v2 — p1E common slice delivered (2026-12-12)

Supersedes `r10-handoff-p1e.md`. That file described a pre-commit state; this one
records what is actually on the branch.

Worktree: `E:/MyNewProjects/Temp/new-api-perf-rawlog-dedup-20261212`
Branch: `perf/raw-log-session-dedup-20261212`
PR: #118

```
ffc778593  perf(capture): add shared message scanner dependency   (msgscan/*, 747 lines)
9bd6bb3c5  perf(capture): share message scans and preserve raw request leases (6 common files)
e266e28b6  test(perf): benchmark durable long-context request logs  (root-owned benchmark)
417b5e514  base
```

---

## 1. What is actually verified — read this before claiming anything

| Commit | Evidence | What it proves |
|---|---|---|
| `e266e28b6` | run 48883482956, **success** | the *benchmark* job ran on the tree that contained only e266. Its step 4 compiles `./common` and `./model` tests and runs tokenkit. |
| `9bd6bb3c5` | **none yet** | root has the commits; CI has not reported on this tree. |
| `ffc778593` | **none yet** | same. |

**Do not say the new common slice is CI-verified.** The only green run is
`e266`, and `e266` predates both capture commits. The honest statement is:
"committed, not yet verified by CI."

The one real CI failure seen on this PR was gofmt in
`model/long_context_benchmark_test.go` (run 48883483045, step 6 "Check changed Go
formatting"). That file is root-owned. All other steps in that run — vet, build,
test, frontend — passed.

### Fixture finding worth reporting to root

The benchmark log prints:

```
LONG_CONTEXT_FIXTURE bytes=2507671 prompt_tokens=585740 model=gpt-4o
```

The subtest is named `2_5mb_600k`, but the assertions are
`>= 500_000` and `<= 800_000`. It does **not** enforce 600k, and no
`longContextBenchmarkMinTokens` constant exists. 585,740 passes silently under a
name that claims 600k. Either raise the fixture or rename the case — root's call,
not p1E's.

## 2. p1E delivered surface — exactly 6 common files + scanner

`9bd6bb3c5`:

```
common/request_message_scan.go   (new)  shared scan + cache
common/request_content_raw.go    (new)  raw capture description
common/body_storage.go                  SnapshotID on memory and disk storage
common/gin.go                           SetBodyStorage / installBodyStorage / CleanupBodyStorage
common/request_content.go               TokenID contract, scan priming, lease release, JSON/multipart projection split
common/body_storage_test.go             8 scan/raw regression tests appended to the existing file
```

`ffc778593`:

```
msgscan/msgscan.go, msgscan/msgscan_test.go   restored verbatim from root commit bec63d042
```

`git log 417b5e514..HEAD -- model` contains only root's `e266e28b6`. **p1E has
not modified any `model/` file.**

## 3. Contract R9 consumes (no `model` import)

```go
func GetRequestMessageScan(c *gin.Context, body []byte) (msgscan.Scan, error)

type BodySnapshotIdentity interface { SnapshotID() uint64 }
```

Cache invariants, all three fixed this cycle and covered by tests:

1. A nil body names the storage installed **now**, so a hit compares that
   storage's `SnapshotID`. A replaced storage invalidates.
2. Passing the installed storage's own backing array reuses the storage entry
   instead of rescanning identical bytes.
3. A body that cannot be read randomly is refused with `errMessageScanSource`,
   never materialized with `io.ReadAll`.

Capture identity, added this cycle:

- `RequestContentSnapshot.TokenID`, set from the authenticated `token_id` inside
  `BeginRequestContentCapture`, which runs after `TokenAuth()` and before any body
  read. `RestoreRequestContent` keeps a persisted `TokenID` and only falls back to
  the context when missing.
- `RequestContentRaw.TokenID` mirrors it.
- Each `RequestContentSegment` carries `Role`, `Canonical` and the exact
  `Start`/`End` span from `msgscan.Segment`, so the store rebuilds the ordered
  message list without rescanning and without guessing canonicalization.

## 4. Ownership after this handoff

| Area | Owner |
|---|---|
| `model/log_request_*`, `model/log_format_test.go`, migrations, controller/router read APIs | **native r10_finish_storage** |
| `model/long_context_benchmark_test.go`, `long-context-performance.yml` | **root** |
| response hook (`relay/.../relay_responses.go`, `responses_websocket.go`, `service/requests_response_binding.go`) | **root** |
| `common/` shared scan + raw capture (6 files above) | p1E — delivered, do not regress |
| `msgscan/` | native R9 owner — **read-only** for p1E |

Worktree currently also holds native edits: `M model/log_format_test.go`,
`M model/log_request_detail.go`, `?? model/log_request_blob.go`,
`?? model/log_request_session.go`, `?? model/log_request_session_test.go`,
`?? controller/log_export.go`, `M router/api-router.go`. Those are not p1E's and
must never be reverted.

## 5. Next three blocks (root's instruction)

### Block 1 — handoff + `/new` (this document)

Save this file plus the current WIP diff to `/new`. Done below.

### Block 2 — read-only review of PR #115

Focus, in this order:

1. **Go/JS parity** — wherever a task plugin and a Go path derive the same
   number (tokens, image counts, seconds, units) from the same body, confirm they
   compute the same value. Look for a JS branch that re-derives with different
   rounding, a different unit basis, or a different default.
2. **observe privacy** — no payload, prompt, summary, finding, model text or
   credential in any observation row, log line, audit event or task plugin
   metadata. Only ids, digests, sizes, statuses, timestamps. Check the
   `description` wording rules for numeric `usageSchema` fields too.
3. **cache mutation** — every path that replaces or closes a request body drops
   the shared scan; `SetBodyStorage` and `CleanupBodyStorage` are the only
   sanctioned mutations. A direct `c.Set(common.KeyBodyStorage, ...)` elsewhere is
   a bug.

PR #115 is reviewed read-only: no commits, no push, findings reported as text.

### Block 3 — P1/P2 independent small blocks from PRIORITY_PLAN

Candidate slices that do not collide with native's `model/` work or root's
benchmark/hook files. Confirm against `PRIORITY_PLAN` before starting.

## 6. Hard constraints

- Product runs: GitHub Actions only. No local Go toolchain exists.
- Git: root commits and pushes. p1E does not commit.
- `model/` is native's. `model/long_context_benchmark_test.go` and
  `long-context-performance.yml` are root's. `msgscan/` is read-only.
- Never revert another role's uncommitted work.
- Never describe `9bd6bb3c5` or `ffc778593` as CI-verified until a run on that
  tree reports green.
