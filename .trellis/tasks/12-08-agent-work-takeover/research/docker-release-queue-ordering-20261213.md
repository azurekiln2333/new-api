# Research: Docker release queue ordering and recovery

- Query: Production pointer ordering risk when replacing a backed-up concurrency group; recovery without canceling/changing old runs; historical tag 403 and version constraints
- Scope: mixed; repository, GitHub read-only API, anonymous public GHCR, official GitHub documentation
- Date: 2026-12-13
- Tree: E:/MyNewProjects/Temp/new-api-docker-fork-hotfix-20261213 at 07e7a89b9c5585be7690d0f45f066d24e574a48b

## Findings

### Conclusion

Changing the group alone does not protect GHCR latest or GitHub latest Release. Historical workflows have unconditional writes and no generation/ancestry guard. New code cannot retrofit their publication logic. Preserving historical runs requires deferring new mutable-pointer promotion until those writers finish; new immutable images/draft assets can be prepared in parallel.

### Observed production pointers and run state

- Anonymous GHCR GET returned the SAME OCI index digest for latest and sha-263130deff98b338025076f94435ac1e8deb41aa: sha256:bde5d2a9f58f751555aa8fc1a65b3eb085145eb4de718154f918e0ef35a249e2.
- GitHub releases/latest returned ID479839668, custom-20261213-fd77e89, target fd77e89b46f25ea0b8555a61622f13c6fe05dc9e, published 2026-12-12T21:23:06Z. Image latest and download latest already differ. This does not identify a deployed application's digest.
- Run49023352946 at 263130deff98b338025076f94435ac1e8deb41aa is completed/failure, attempt1. All validations and both image builds passed; multi-platform publication job150841328104 succeeded at 2026-12-12T23:29:33Z. Draft job150845217901 failed at 23:32:03Z; downloads/final publication skipped. This is partial publication.
- Draft step logged release not found followed by HTTP403 Resource not accessible by integration at POST /repos/azurekiln2333/new-api/releases. Setup explicitly granted Contents:write, runner2.338.2. The exact custom-20261213-263130d Git tag returned HTTP404.
- Run49023849121 at aba570c25e06f5f099fd8dfeaad66d8c79e4a3ba has top-level queued but backend/DB2/DB4 actually in_progress and E2E success at 2026-12-13T00:18:43Z. No failure conclusion: delay is distinct from failure.
- The most recent100 docker-fork runs contained11 noncompleted entries: that active run plus10 pending, through49040748266 at07e7a89b9. No healthy run was canceled.

### Files found and code patterns

Paths below are relative to inspected tree; historical locations explicitly name the commit.

| File:line | Description / evidence |
| --- | --- |
| .github/workflows/docker-fork.yml:14 | Workflow group fork-image plus ref; cancel-in-progress false; queue max. Comment still claims only newest waiting run survives, inconsistent with queue:max. |
| 263130def:.github/workflows/docker-fork.yml:139 and :145 | One unconditional imagetools command writes latest plus SHA/custom tags. |
| 263130def:.github/workflows/docker-fork.yml:154 | Draft depends on image publish; draft failure does not undo latest image. |
| 263130def:.github/workflows/docker-fork.yml:176 | Missing release invokes draft creation at exact SHA; no existing-tag preflight. |
| 263130def:.github/workflows/docker-fork.yml:214 | Final release edit unconditionally sets latest. |
| .github/workflows/docker-fork.yml:143, :149, :251 | Current source still has both mutable pointer writes; Electron additions did not add ordering guard. |
| .github/scripts/upload-draft-release.sh:15 | Upload-only existing-draft path verifies exact tag/SHA/draft, asset name/size/state. Protects identity, not initial draft creation or latest. |
| .github/workflows/electron-build.yml:135 | Ancestry check accepts any ancestor of main, including stale commits. |
| .github/workflows/electron-build.yml:353 | Per-tag asset concurrency cannot serialize distinct tags/latest. |
| .github/workflows/electron-build.yml:407 | Draft-aware exact-tag lookup and source identity; unrelated to latest generation. |
| electron/release-config.cjs:6 and :36 | Custom tag validation and Windows-safe desktop version derivation. |

The aba570c25 workflow body has the same unsafe publication sequence as263130def. git diff fd77e89 263130def --name-only -- .github/workflows returns .github/workflows/ci.yml. Thus the failed target contains changed workflows relative to the latest published release. GitHub rulesets GET returned an empty list.

### Tag 403 and narrow recovery design

This failure is initial release creation against an absent tag, distinct from the softprops existing-draft lookup/upload bug. Upload-draft-release.sh does not fix this stage. Contents:write was present; blindly retrying unchanged inputs is not a repair.

Official Create a release API documents Contents:write OR Contents:write plus Workflows:write permission sets. It says target_commitish creates a missing tag and is ignored when the tag already exists. Absent tag + workflow-bearing target changes + contents-only integration token is consistent with the workflow ref-creation restriction. The exact job log does not name that policy; it does not prove this is the exclusive 403 cause.

Minimal recovery: an authorized owner credential with required contents/workflows capability pre-creates the EXACT custom tag at the EXACT SHA, verifies its peeled target, then old draft creation can reuse it. This is repository data recovery, not a historical workflow edit. No such write was performed here. Do not invent a workflows:write GITHUB_TOKEN YAML permission, substitute a moving main target, or assume a rerun uses the retriggering actor's privileges.

### Minimal recommendations

1. Keep the current group for strict serial publication and let it drain. Report genuine failed stages separately from pending backlog.
2. If changing the group to unblock builds, new-group jobs publish SHA/custom images and draft assets only. Defer GHCR latest and Release latest promotion until ALL historical latest-writing runs finish, including reruns. A guard added only to new runs cannot restrain old unguarded writers.
3. After drain, promote one verified desired digest and matching complete Release under one stable promotion lock. Compare the last promoted generation/ancestry INSIDE that lock. FIFO alone is not a source-freshness check.
4. Immediate new latest plus still-running old unguarded writers cannot provide strict zero-overwrite. A reconciler restores latest afterward but permits a rollback interval; registry immutability blocks intended future writes and makes historical writers fail. No transparent interception mechanism exists in inspected repo.
5. For recovery deployment, pin a verified SHA/digest. Longer term, advance latest after complete image/download verification; current image pointer advances before binary/Electron success.

### Version and platform constraints

- Current official concurrency docs support queue:max: up to100 pending, extra entries canceled when full. queue:max with cancel-in-progress:true is invalid. FIFO uses time ENTERING concurrency wait, not dispatch creation time; dispatch ordering is not guaranteed. This is not a local runner-version problem.
- Custom tags: custom-YYYYMMDD-7..40 lowercase hex SHA prefix; full source SHA40 lowercase hex. Desktop version: year.(month*100+day).firstParentCommitCount, valid calendar date, components/count bounded to65535. Current first-parent count384. Appending a recovery/run suffix breaks this contract.
- Source/tag identity and full history remain required. Current Electron setup uses Node22; server release binds Go via go.mod and Bun1.4.4. Windows/Linux installers are required; macOS is optional.
- Official rerun docs: same original SHA/ref and original triggering actor privileges; rerun within30days, at most50attempts. A new main workflow commit does not retrofit a historical run.

### Related specs and external references

- .trellis/spec/backend/merge-release-contract.md:20: fork GHCR uses main docker-fork; :31 and :45: pending/failed is incomplete, verify exact SHA/jobs/assets.
- .trellis/workflow.md: persistent research and evidence boundaries.
- Official concurrency: https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency
- Official Release API: https://docs.github.com/en/rest/releases/releases#create-a-release
- Official reruns: https://docs.github.com/en/actions/managing-workflow-runs-and-deployments/managing-workflow-runs/re-running-workflows-and-jobs
- Official pages were read by HTTP GET after web tool returned no body. Read-only git show/diff/log/rev-list, gh GET/run view/list, rg, source and public registry reads supplied evidence. No tests/builds/runner/Herdr/PR actions.

## Caveats / Not Found

- No legacy-run interception or latest freshness mechanism found. Root should re-read pointers/run status immediately before promotion because these observations are snapshots.
- Authenticated package-version listing returned403 missing read:packages; anonymous GHCR manifest GET succeeded and established digest equality without exposing tokens.
- Only this research file was written. No recovery mutation, publication or deployed-application check was performed.
