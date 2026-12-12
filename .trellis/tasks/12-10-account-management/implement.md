# Implement — account management parent (dispatch plan for root)

The children are planned: each has `prd.md`, `design.md` and `implement.md`. Root dispatches each child to a Pi as Pis free up, with the brief = `pi-rules.md` + the child's three files + the parent `prd.md` + the research file. Root does not wait for user approval. The remaining user decision is production CPA force-model-prefix when child 5 reaches it.

| Order | Child | Can start | Pi |
|---|---|---|---|
| 1 | `12-10-account-store` | in progress; `feat/account-store-20261211` | p2, coordinated by `wAC:pJ` |
| 2 | `12-10-proxy-management` | now, branch on child 1 until it merges | `wAC:pS`, coordinated by `wAC:pR` |
| 3 | `12-10-cpa-credentials` | backend steps 1–4 now; frontend after child 1 merges | `wAC:pT`, coordinated by `wAC:pR` |
| 4 | `12-10-account-pool-channel` | steps 1–3 now; wiring after child 1 merges | `wAC:pW`, coordinated by `wAC:pR` |
| 5 | `12-10-cpa-channel-binding` | after child 3 merges | `wAC:pT`, coordinated by `wAC:pR` |

Merge order: child 1 → 2 → 3 → 4 → 5. Each merge triggers a release. Batch merges when several are green.

Shared contract owned by child 1: `common/secret_box.go` (`SealSecret`/`OpenSecret`, requires stable `CRYPTO_SECRET`). Children 2–5 and `12-10-site-model-moderation` import it and never re-implement it.

Open decisions (ask the user once, when reached; work continues meanwhile):
- Child 4 ships Claude and Codex; approved platform expansion, quota-paused scheduling, admin log attribution and per-channel bindings overrides/shared wide dialog are queued in P2 under `12-12-sub2api-pool-platforms-and-antiban`. They do not expand the current PR #104 acceptance.
- Child 5: turning on `routing.force-model-prefix` on production CPA (binding works without it, but exclusivity does not).

Navigation (default, no question needed): Admin → Accounts and Admin → Proxies, root only, after Channels.

Production precondition: the server must have a stable `CRYPTO_SECRET` (or `SESSION_SECRET`) set before accounts are created. Root checks the deployment env and tells the user if it is missing.

## Dispatch checkpoint — 2026-12-11

- User assigned children 2–5 to root `wAC:pR`; child 1 and R42 remain owned by root `wAC:pJ`. R45 moved to `wAC:pX`: report only, no product edits. After R45, pX reviews this line's PRs in fresh sessions.
- Dedicated worktrees: `E:/MyNewProjects/Temp/new-api-proxy-management-20261211`, `new-api-cpa-credentials-20261211`, and `new-api-account-pool-20261211` under the same Temp directory. They started from child 1's branch at `8a72f842d`. Integrate the committed secret-box dependency when pJ releases its exact SHA; until then write independent tests and implementation. Never copy p2's uncommitted files.
- Full briefs and preserved recovery sessions are outside the repository in `E:/MyNewProjects/Temp/new-api-account-root-20261211/`. Every brief includes pi-rules, parent requirements, child requirements/design/steps, and the research handoff.
- Root owns Git writes, PRs, Actions, merge and release. Open each PR with its tests commit so Actions records the failing baseline before pushing implementation; feature-branch pushes alone do not trigger the existing CI workflow.
- All product commands and verification run in GitHub Actions. New database tests must exercise real SQLite, MySQL and PostgreSQL, including released-schema upgrade and repeated migration. New UI specs explicitly cover desktop/375px and both themes.
- Keep a herdr status wait active for each Pi. On wait return/timeout inspect all owned panes; handle idle, blocked, done, unknown, missing panes or upstream errors within five minutes. Preserve session and WIP before resets; restore sol/max and the complete brief.
- Report to `wAC:pN` only when a PR merges, a release finishes, a user decision is needed, or a task has been blocked for over one hour; use one line with the outcome and PR/run ID.
- Account-pool capacity must consume pJ's R42 shared Redis lease contract. It must not restore the old database drain gate or introduce another admission counter.

## Session rotation and recovery — 2026-12-12

- Root `wAC:pR` restored state from live panes, current task artifacts and RELEASED reports. All four owned Pi sessions were checkpointed, copied for preservation, reset with `/new`, restored to `newapi/gpt-6.1-sol` / `max`, and given the complete brief plus their checkpoint. Existing worktrees and product WIP remain in place. Checkpoints and full briefs are in `E:/MyNewProjects/Temp/new-api-reset-20261212/`, named `pS`, `pT`, `pW` and `pX`. Old session files are not used to resume work.
- Rotate each Pi after two hours or 80 turns, whichever comes first. Save task, worktree, file hashes, SHA, RELEASED slices and next action before resetting; if the Pi cannot write, root writes the checkpoint from the pane and Git state. A 401 triggers immediate rotation; for 503/socket errors wait 60 seconds before continuing, and rotate after three consecutive instances. Resume the existing work rather than starting over.
- Current hosted baselines: child 2 PR #102 (`a3c82b6f6`, run `48830569353`) and child 3 PR #101 (`32a5a2b41`, run `48829892888`) have the expected missing-implementation compile failures. Child 4's RELEASED Codex contract tests were pushed as `65ee071a2` in draft PR #104; run `48844768690` records its baseline. Existing frontend/Playwright passes on backend-only test commits are not acceptance evidence for the unfinished new pages.
- Child 1 remains pJ/p2-owned. Shared secret-box implementation `b94f2d154` is already integrated; pJ commits the frozen account/CAS/parser priority slice before downstream integration. Child 4 requires p4's formal global account-pool identity and lease API, with p5 reviewing the same account shared across channels and gateways.

## Hosted integration checkpoint — 2026-12-12 02:35 +08:00

- Child 1's committed priority implementation is `20909b587`, following tests `7f6f7b7e3`. Root integrated it into child 3 (`eed7a843a`, PR #101) and child 4 (`154d1af82`, PR #104), preserving their unreleased WIP. Child 2 will integrate after its overlapping model registration and migration probe are released. Follow-up escrow/UI work remains owned by pJ/p2.
- Child 4's tests `65ee071a2` produced the expected missing `CredentialProvider` / `RefreshCodexCredential` errors in completed backend job `150194029663` of run `48844768690`; later pushes canceled the other unfinished jobs. The four RELEASED implementation files were checked against their hashes and pushed as `6f1547b00`. Step 3 refresh files remain unreleased.
- Child 4 run `48846939181` passes the Codex package tests but fails service compilation at child 1's `service/account_data_test.go:73` (pointer passed to a value parameter), and flags formatting in four child 1 files. pJ owns both fixes; root has supplied the actual job log and Actions formatter patch and will integrate the formal fix SHA. No local product commands were run.
- Child 2's added regression for zero/negative proxy mutation IDs was released, reviewed, and pushed separately as `96baf7c7d` in PR #102; five model/migration implementation paths remain WIP.
- All four current Pi sessions have individually measured requests above 600,000 input plus cache-read tokens. This evidence comes from the current session usage records, not cumulative terminal counters or old sessions. All four remain active; R45 is still a read-only report in progress.

## Formal dependency and lease contract checkpoint — 2026-12-12 02:53 +08:00

- Child 1's formal fix `c540733cc` corrects the import test value argument and applies the Actions formatter patch; its production API is unchanged. Root merged and pushed it into child 3 as `3ee4414eb` (PR #101, run `48850661250`) and child 4 as `072b78a99` (PR #104, run `48850764334`), preserving all unreleased work. Both new runs are still pending; no green result is claimed.
- Child 2's `96baf7c7d` test increment has actual missing-implementation red in run `48847921640`, backend job `150205305723`. The log is preserved outside the repository as `new-api-reset-20261212/pr102-96baf-backend.log`; model and migration implementation remains unreleased.
- p4 released the global-account addendum in external `r42-lease-contract.md`. One canonical Redis ZSET `new-api:capacity:{leases}:owners:v3` owns each attempt's channel/pool/entry/account vector. `account:<Account.Id>` is global across channel bindings and gateways. pW uses either `WithAccountCapacitySelection` before the existing acquisition or the explicit `AcquireAllocationAccountCapacity` alternative, never both; samples use `ReadAccountConcurrency` over the same owners. p4 still owns implementation; pJ integrates the formal Account dependency into R42.
- Root prepared child 4's explicit three-dialect `TestAccountPool` selector with real Redis and race coverage in its dedicated worktree. It will be committed with the released tests before implementation. Child 3 adds its explicit `TEST_CPA_DIALECT` loop and same-router concurrency regression: distinct auth indexes can wait for the shared send permit, and transient busy does not enter the negative cache.
- After another upstream error, pX was checkpointed and reset at 02:39:48, restored to sol/max, and given the full brief plus checkpoint. Its new session is `01a26667-7d93-7183-84ff-64eb9a764407`; old session token measurements do not apply. R45 retains its draft evidence and remains unreleased. All four owned panes are working; their background herdr waits remain active.

## Released backend slices and rotation checkpoint — 2026-12-12 04:02 +08:00

- Child 2 PR #102: model regressions 5a22103f8 failed as intended in run 48854820534/backend 150229799663; the five encrypted model/migration files were pushed as e7cbbecd9. Formal child1 c540733cc was merged as 3473061a8, preserving both registrations and migration probes. Service probe/fallback/Clash tests b55d479b5 failed on missing ProxyProber/ImportClashSubscription in run 48859245206/backend 150245345963. Its source-bound Actions formatter patch was pushed as 42e24f951. The five Tx/service implementation files remain pS WIP, not released.
- Child 3 PR #101: tests and explicit three-database workflow b9af9a787 produced missing CPA symbol errors in run 48855046247/backend 150230539652. A complete source-bound formatter artifact was applied as 75f3e6264. Twelve backend settings/client/proof/router/migration files were checked against RELEASED hashes and pushed as 86a38068f; run 48863434749 is pending. Independent static review identified unknown network outcomes clearing admission state and MySQL collation-equivalent option names bypassing the CPA namespace guard. pT is adding same-router regressions before fixes. These findings block final acceptance, not continued implementation.
- Child 4 PR #104: f26dbb438 failed with undefined AccountCredentialRefresher in run 48855631732/backend 150232725126. Hosted test formatting was pushed as bd098cbc3, then the three RELEASED refresh/selection files as 032c3623c. Run 48860309147 has passed root/module vet and builds; backend tests and real three-engine/Redis/race gates are still running. Static review found a pre-dispatch failure retaining an unused refresh intent; pW owns the exact-owner CAS cleanup regression and fix. R42 formal implementation is still pJ/p4-owned.
- pS rotated at 03:43:19 to session 01a266a1-a5ee-76a8-809b-67c97ffa4be6. pT checkpoint/session were preserved and it rotated at 03:53:19 to 01a266aa-cc40-700e-a0c1-c86f540a6974. Both resumed the full original brief plus checkpoint on sol/max, preserving all work. pW's next two-hour deadline is 04:13:10; root has requested its checkpoint. pX session 01a26690-88f4-7183-84ff-64ed851623cb continues R45; the audit report is not released and must not be committed as final.
- Four herdr state waits are active. No new account-line PR has merged or released. Child1 follow-up-v2 and final merge remain pJ-owned; frontend/wiring and child5 retain the original dependency gates. No local product command has run.

## Hosted review checkpoint — 2026-12-12 04:50 +08:00

- Child 2 PR #102: the five released Tx/probe/fallback/Clash files matched their hashes and passed independent static review, then were pushed as 11ef5181a after the existing b55d479b5 actual missing-symbol red. The real three-engine service fixture is 7711e1f33. Optional mihomo tests followed as 876bff8fa; model/service implementation is still pS WIP. Run 48871827373 is queued.
- Child 3 PR #101: security tests 4b0a50106 actually failed in run 48867813046/backend 150275994122 for unknown outcomes, implicit keep-alive replay, peer cache invalidation and ordinary option isolation. The source-bound hosted test/probe formatter patch is 685b9d4cc; four released fixes are 83313a100. Independent review closes three defects in source and identifies an additional empty-namespace first-insert MySQL alias denial-of-service case; pT adds a regression before its fix. The earlier minimum-MySQL startup failure was registry bearer-token HTTP504, not a product test result. Run 48872585626 is queued.
- Child 4 PR #104: b051a3555 failed as intended in run 48866342907/backend 150270766374 for coordinator_error and administrative_disable before token dispatch. Exact released cleanup source was pushed as 3a46ef497. Lifecycle tests 371ff057a cover same-token resealing, setup-token final-hour use and full 24000-byte public credentials; 88f529767 adds successful rotation preservation across in-flight metadata reseals while refusing a different intent owner. Implementation remains pW WIP; the credential budget requires p2 official source. Fresh pX review also confirms the outer error-recovery path must compare token identity, not envelope inequality.
- pW rotated at 04:16:27 to 01a266bf-fd11-71d6-8f93-ef98c862b128; pX began fresh PR104 review at 04:17:52 in 01a266c1-465c-7183-84ff-64ee91f1acdf. R45 was released and copied unchanged into takeover research/single-source-audit.md, committed as d91f8d9ca and reported to pN. Its findings remain report-only. Current monitor/checkpoints and logs live in the external reset directory; no old sessions are read.
- Child1 formal follow-up 66c8ecf88 exists, but its numeric projection correction and internal intent budget are still pJ/p2-owned pending official SHAs. R42 tests progressed to 23d3b1a60; production remains unreleased. All four owned Pis are working with active herdr waits. No account PR is merged or released; remaining UI, relay wiring, final reviews and release tracking retain the original order.

## Hosted review checkpoint — 2026-12-12 06:00 +08:00

- Child1 formal 3d2a3e1bf is integrated into all three branches. The new actual failure in PR #101 run 48881520845/backend 150324068504 demonstrates that redacting different metadata keys to the same name loses a safe value; pJ/p2 owns its correction. Internal refresh-intent budget tests are official eba891312; implementation and R42 still require their owners' formal SHAs.
- Child2 PR #102 aea2d75e8 contains the expanded mihomo recovery/authentication regressions. Prior run 48879205530/backend 150316150844 records missing implementation symbols; six mihomo/model source paths remain pS WIP. Root downloaded the source-bound format artifact. Root routes, frontend, Playwright and remaining proxy integration are unfinished.
- Child3 PR #101 dd04ecdbc applies the empty-namespace guard after actual MySQL failures in run 48875984441/job 150304876571. Quoted ordering and publication fixture repairs are 76a5a5056; its model package passes, while the legacy Passkey failure callback and child1 projection collision still fail. Tests 225f15b56 add all five routes' negative-role matrix, provider-envelope isolation and final-display redaction. The corresponding service-only source is released and awaits actual test failure before push.
- Child4 PR #104 183f927a3 adds pre-dispatch reseal regressions after lifecycle tests 504756d54. Released refresh source-v2 hash 297B1DA5F715CE9FF9656408D042E0C76DFAA59248844D2E0BF052AACDA28576 passed independent static review; run 48880943139 must establish the red baseline. Claude OAuth adaptor tests are released separately; implementation continues. Real three-engine/Redis/race acceptance and relay wiring remain incomplete.
- pS and pT resumed new sol/max sessions at 05:24 and 05:26. pW reached the 80-turn rotation limit and is checkpointing for reset; pX continues its fresh PR #101 review. No account-line PR has merged or released. Approved P2 platform expansion and bindings UI remain queued; only production CPA force-model-prefix still needs a user decision when child5 reaches it.

## Priority change (user, 2026-12-12)

User: "就单凭证的导入导出优先做完 再来加路由调用 CPA的还有所有凭证的先做完导入导出 做完前后端我支持管理了我支持看额度了再来加路由".

Phase 1 ships first and alone: credential management only, with no relay use.
1. Backend: #97 account store, #104 credential refresh, #101 CPA settings/credentials and #102 proxies. Fix the red checks and merge.
2. Frontend Accounts page (root only): list, search/filter, create/edit/delete, batch actions, details, and import/export, plus a CPA source tab, quota/usage bars and Playwright.
3. Import/export for every credential source: sub2api `DataPayload` export, CPA auth files (Phase 0 of `12-12-sub2api-pool-platforms-and-antiban`), single-credential JSON import/export, and the *2api credential imports from `12-12-multi-2api-credentials-and-cnb-org`. Import and display come first; their OAuth login flows come later.
4. Quota display for each source that exposes one: Claude 5h/7d, Codex primary/secondary windows, CPA credentials, CNB credit and WorkBuddy credit.

Phase 2 starts only after phase 1 is released and the user has used it: the account-pool channel (`12-10-account-pool-channel`), CPA channel binding (`12-10-cpa-channel-binding`), per-channel account priority/weight, low-quota auto-disable and the R52 log account column. Routing work in progress is paused and kept on its branch, not deleted.
