# Verified takeover evidence — 2026-12-08

## Coordinator change — Claude wAC:pG takes over from Codex wAC:pF (2026-12-10 03:00 +08:00)

- User ordered (2026-12-10): hand over the Codex pane in the same herdr workspace, read its session and progress, close it, and dispatch the four Pi immediately on gpt-6.1-sol with very long context.
- Codex main session `01a25a69-13dc-7000-a03c-87d91c06604d` (last record 2026-12-09T18:32Z) copied to `E:/MyNewProjects/Temp/new-api-claude-pg-takeover-20261210/codex-pF-main-session-01a25a69.jsonl` (SHA256 0afe0016868ef112823b5bcd7e1b9a83268e04325943149123314a2b1ceab8f9); its last complete state summary (18:11Z) is `codex-final-summary-1811.md` and the final pane is `codex-pF-final-pane.txt` in the same folder. That summary supersedes the 16:10 UTC checkpoint below for PR heads and CI runs.
- Codex stopped on an upstream 503 at ~18:25Z right after saving all four Pi sessions and WIP (`new-api-codex-pf-handoff-20261209/pX-reset-20261209-1819-socket/`) and opening fresh sol/max sessions; no redispatch had been sent. The new root redispatches them.
- Codex native agents finished before closure, with releases not yet committed by root:
  - final_acceptance: PR84 tests `web/src/features/subscriptions/__tests__/active-users.test.tsx` SHA256 900CE6331A64102BF31C9755AA6FDFB581779589220F802C6147415203F2BCE8 and `user-subscriptions-dialog.test.tsx` 92D5C60841D5BEBED501ACA4C8BD47625DD075BABC6FF573175B288F1A77CF82 (34 curly fixes, actor-switch, StrictMode, language retry, real adapter cases) in `new-api-subscription-admin-20261209`. Root must verify hashes and commit.
  - route_visibility_check: `pr76-bdf-browser-diagnosis.md` — PR76 browser failure is E2E API quota exhaustion plus the 15-minute frontend job limit; no routing assertion failed. Port the reviewed 5000 E2E API bucket and 30-minute frontend timeout to PR76.
  - visibility_auxiliary: `pr84-76e-locale-artifact-review.md` — artifact verified; 11 approved keys match in 7 locales, plus 5 keys already in main's generator (16 net new). Root decides and applies.
- New user task created: `.trellis/tasks/12-10-site-model-moderation` (AI review of blocked-word hits with a site model). Planning only; design by a Pi, user confirmation before implementation.

## Active continuation — 2026-12-09 14:55 +08:00

- Root merged latest main `48a0c54fe` into PR70's worktree with no commit.
  Automatic merge has zero conflicts. HEAD remains `60028ea6a`, MERGE_HEAD
  is `48a0c54fe`; p5 owns the cross-feature source review, with no Git writes.
  `mapping-final-acceptance.md` accepts the old baseline only; the pending
  new report is `mapping-integration-review.md`. Do not commit before release.
- PR77 final browser acceptance is complete: 27/27, no retry/flaky/skip,
  and root viewed all three 3/2/1-column screenshots. Frontend 4562 tests and
  backend passed. CI `48242800727` still awaits its final database/race steps.
  Exact checkout `3fe000639` has actual parents `01cf0bc3e` + `1f4924d73`;
  the report event's stale base metadata does not override the Git parents.
- PR73 browser 28/28, frontend 4576 tests, backend and performance passed.
  CI `48242167748` now has a real minimum-MySQL failure: the 5.38 MiB
  reclamation fixture exceeds the dedicated 5.7.8-rc container's packet cap.
  Four fresh/upgrade/shared/independent reclamation branches fail on INSERT,
  before maintenance. Other capacity/publication assertions passed. Full
  source-bound JSONL is in `pr73-mysql57-48242167748/`. After PR70 release,
  p5 owns only the dedicated container configuration in ci.yml; preserve the
  fixture and strict reclamation assertions. PR73 remains blocked by this gate.
- PR78 CI `48241929027` completed failure. p2 retains three Go WIP paths
  plus its authorized frontend corrections. Latest reasoning identifies
  map-batch RETURNING needing a pointer, PostgreSQL bare-parameter comparison,
  a disabled-plan fixture overwritten by an existing default, RTL role types,
  widened kind union, mock lint and preselected-combobox initial focus.
  `subscription-ci-fixes.md` remains pending; root must not consume the WIP.
- PR67's first merge remains uncommitted and owned by p3. PR76 now has all
  seven intended dirty paths, including the distinct-channel-set E2E, and is
  still owned by p4. Both release reports remain IN PROGRESS.
- Additional 14 clean merged worktrees were verified as ancestors of the
  successfully released manager commit, detached, moved into ARecyclerBin
  and had their local/remote branches removed. Manifest:
  `recycled-merged-worktrees-1437.json`. Dirty and unfinished trees preserved.

Upstream failures caused further preserved recoveries, not token limits:
p2 socket reset at14:51; p3 explicit rate-limit redispatch count1 at14:51;
p4 explicit rate-limit redispatch count2 at14:53. Socket/502/503 CPU overload
do not count as concurrency failures. All were restored to sol/max and fully
redispatched; p5 retained its session. Latest full prompts are
`pi-p2-recovery-1451.txt`, `pi-p3-recovery-1451.txt`,
`pi-p4-routing-rate-retry2-dispatch.txt`, `pi-p5-mapping-integration.txt`
and `pi-p5-next-mysql57.txt` in the external snapshot folder.

Root re-read original pi-rules.md and reinforced its exact600k input+cache
minimum, measured from individual session requests, before subsequent edits
or final source conclusions. Current restored sessions are loading complete
source toward that minimum; do not claim they have all reached it. No
cumulative terminal R value establishes current context size. The80-turn
checkpoint continues work; only actual failures or over100turns trigger reset.

## Delivery checkpoint — 2026-12-09 14:30 +08:00

- PR74 passed independent p2 acceptance and root visual review at head
  `e83a6fe78`; CI `48220852477` and locale `48220852481` succeeded.
  Browser 27/27 passed with no retries or skipped cases; frontend 4562 tests
  passed. The actual three relational engines and all 35 migration stages
  were checked. Merged as `a340d002c45358911a8969946c89b53a7ce6094e`.
  Release `48243829304` is running; worktree recycling follows release success.
- PR73's model-bound query correction was independently reviewed and pushed
  as `929f38868`. CI `48242167748` backend/frontend and performance run
  `48242167736` passed; browser and database checks are still running.
- PR77's browser alignment expectation now matches Chrome's `flex-start`;
  only that assertion changed, with 3/2/1 column, overflow and behavior
  assertions retained. Head `1f4924d73`, CI `48242800727` running.
- PR78 is open as a draft. Source `d88515089`, reviewed main integration
  `31a9fabf5`, exact hosted Go formatting `4e9a7aad6`, and nine generated
  subscription keys across seven locales `0b0675e32` are pushed. Source-bound
  locale generation succeeded. CI `48241929027` exposed actual backend,
  frontend and database failures; p2 owns the original 49-path slice and
  is fixing these after releasing PR74.
- PR78 database evidence includes a PostgreSQL parameter type failure when
  renaming a consumed subscription code, the disabled-plan fixture failure
  on SQLite/MySQL, and the first controller subscription batch failure.
  Complete logs are preserved externally; no database compatibility claim.
- p3 retains PR67's 16-path in-progress merge; its narrow existing Name E2E
  role correction is authorized. After release, root must commit that merge,
  then integrate current main's R19 candidate fix and recheck both features.
- p4 retains PR76 routing repair ownership. Its explicit rate-limit recovery
  count is one; later successful calls followed the displayed socket error.
- p5 retains PR70 baseline acceptance. Its old green head has not integrated
  PR72/75/74; root must merge current main after the report is released and
  rerun final integrated checks before merging.

All four Pi were observed executing tools on sol/max, with latest session
requests between 147k and 346k input plus cache at 9–42 assistant turns.
The 600k–900k context contract remains; no token-count reset cap is reinstated.
Root owns Git, CI and release, and continues supervision beyond dispatch.
Evidence is under `E:/MyNewProjects/Temp/new-api-codex-takeover-20261209/`,
including `candidate-integrated-acceptance.md`, `raw-log-table-binding-fix.md`
and `api-address-alignment-fix.md`. Remaining original source queues and root
untracked `.trellis/tasks/12-08-long-context-cpu/research/` are preserved.

## Active supervision and context correction — 2026-12-09 14:00 +08:00

The original `pi-rules.md` section 0 explicitly requests very long context
(600k–900k). The supervisor's later 150k/200k reset rule was not a user request
and is withdrawn. All four Pi received this correction: retain complete relevant
source and continue; checkpoint around 80 turns without stopping; preserve and
reset on an actual connection/rate failure or more than 100 turns. Do not reset
solely because input/cache tokens exceed 200k. The user repeatedly requested
continuous supervision and delivery, not a final reply at dispatch.

- p2: PR74 final integrated acceptance at `e83a6fe78`, CI `48220852477`
  and locale `48220852481` success. Root inspected both actual candidate
  screenshots and the manager desktop/mobile artifacts. p2 was reset after
  a real 524 and also owns two pointer-argument corrections in the released
  subscription worktree before returning to acceptance.
- p3: PR67's existing 16-file merge, preserving concurrency and main manager
  Name/Remark, metadata, batching, paging and preferences. Ownership retained;
  its report is explicitly IN PROGRESS.
- p4: PR76 routing source and regression corrections, resuming preserved WIP.
- p5: PR70 independent final acceptance at `60028ea6a`. The prior context-only
  reset is recorded as a supervisor mistake; its complete task and artifacts
  were preserved and redispatched, and the context-limit instruction withdrawn.

PR77's released keyboard regression and hosted formatter changes were committed
as `e14f9ddb6`, then main integrated as `401bd2fda`. CI `48238872534` is running;
backend passed. PR73's missing import and exact hosted-format change were pushed
as `9b27bd34e`; CI `48238965810` backend now fails the actual regression
`TestLedgerTaskSubmissionSnapshotStates/recorded` (`storage_failed` instead of
`recorded`). Full completed-job logs were obtained directly through the Actions
job API while the database/frontend jobs continue. This failure remains open.

Subscription codes' 49-path source was released without product execution.
The independent GORM NULL claims were disproved; no pointer-schema or NULL
backfill change is justified. Root found two value-versus-pointer call arguments
in `PurchaseSubscriptionWithBalance` and assigned the narrow correction to p2.
Source integration, PR, generated locales and hosted acceptance remain pending.

Manager release `48215804279` completed successfully with all 13 jobs. Existing
merged-worktree recycling remains as recorded below. All new recovery files and
reports are under `E:/MyNewProjects/Temp/new-api-codex-takeover-20261209/`.

## Immediate Pi redispatch and integration — 2026-12-09

The user explicitly requested closing the retired Codex pane and dispatching
the four Pi, with special attention to excessive context. This supersedes the
earlier statement that pC closure was not requested. Saved pC's final screen to
`wAC-pC-before-close.txt` in the takeover snapshot directory, then closed
`wAC:pC`; Herdr returned `type: ok`, and the fresh workspace inventory contains
only coordinator pD and Pi p2/p3/p4/p5.

All four Pi received complete assignments and were observed `working` on
`newapi/gpt-6.1-sol` / `max`. p2 had 56 assistant turns at dispatch; p3/p4/p5
used fresh sessions. Prompts require checkpoints around 80 turns and preserved
`/new` recovery beyond 100. Current ownership:

- p2 released the PR73 minimum-MySQL SQL observer correction, then started the
  independent PR70 final source/actual CI/database/browser acceptance audit.
- p3 owns PR77 API-card failures and source-bound hosted formatting. A new 524
  interrupted its first request; the session and complete prompt were saved,
  `/new` issued, sol/max restored, and the whole task redispatched.
- p4 owns PR76 visibility/polling, six unit failures and TypeScript corrections.
- p5 owns subscription-code completion and verification of the GORM NULL claim.

Root integrated PR74 with current main after verifying the generator equals
the exact main parent plus the exact candidate translation block. Pushed
`e83a6fe78`; CI `48220852477` is running and locale `48220852481` succeeded.
Raw-log fixes were reviewed and pushed as `acf3c7322`, then current-main
integration as `cf4d89279`; CI `48221036373` has a failed backend job whose
source-bound logs were downloaded for diagnosis; remaining jobs are running.
PR67's nine released paths were committed/pushed as `fdbbb6eca`; current-main
merge is in progress with 16 conflicted paths. Preserve both concurrency and
Name/manager features; no merge completion or hosted acceptance is claimed.

Homepage release `48215159273` succeeded at `f96d4a213`. Manager release
`48215804279` is running at `1b00bfcbe`; this is publication evidence, not a
new live deployment probe. Source-only queues and untracked tokenizer research
remain preserved.

Further recovery: p2's last successful request used 409,984 input plus 12,690
cache-read tokens at 60 turns. Its session was preserved and reset; p5 was also
preserved/reset after 503 CPU overload and temporary-upstream failures. p4's
socket interruption was recovered in the same way. Complete tasks were
redispatched with sol/max and bounded-log/context-volume instructions. PR73's
actual backend blocker is `model/log_request_capacity.go:373 undefined: strings`;
p2 owns the missing import and one source-bound Go formatting correction before
returning to the PR70 audit. The formatter source is tested merge `439f4468`.

Clean, fully merged PR72/75 worktrees were detached and moved with
`git worktree move` into `E:/MyNewProjects/Temp/ARecyclerBin/`. Both local and
remote feature branches were removed after successful ancestor checks. No
unmerged worktree or branch was removed.

Latest dispatch checkpoint (2026-12-09 11:45 +08:00): upstream socket/524/503
failures recurred; preserved sessions/screens precede each `/new`. Fresh Herdr
inventory again shows all four Pi working. Current p2 owns only the two-path
PR73 import/hosted-format fix, then needs redispatch to the pending PR70 audit.
p3 owns PR77's three dirty formatter paths and final source release; PR67's
16-path integration task is saved externally in
`pi-p3-next-concurrency-merge.txt` for dispatch after that release. It is not
being edited by root. p4 continues PR76 and p5 the subscription NULL review.
Do not infer delivery from working status. Complete prompts and live sessions
are in the takeover snapshot directory; preserve unfinished trees.

Also retired 23 already-clean worktrees' branch refs in ARecyclerBin after
rechecking every head is an ancestor of main. Three corresponding remote refs
still existed and were removed; the worktree files remain detached in place.
The exact manifest is `merged-recycler-branches.json` in the snapshot directory.

## Supervisor pD recovery and priority integration — 2026-12-09

Coordinator `wAC:pD`, session `01a25876-0eb7-7553-9e5f-1a0d85c73b0a`,
resumed this existing approved task after the user requested takeover from idle
Codex pC. The previous supervisor stopped after repeated upstream-rejected
errors. All four Pi were idle at intake; their screens alone did not establish
delivery. No new task was created. The current request does not ask to close pC.

Snapshots, eight dirty-worktree manifests, tracked patches and untracked files
are preserved under `E:/MyNewProjects/Temp/new-api-codex-takeover-20261209/`.
The root tokenizer research remains untracked and outside this change.

- PR72 homepage head `c022b9397` passed CI `48165411256`, locale
  `48165411214`, Playwright 25/25, all seven final screenshots, and 35 migration
  phases. It merged as `f96d4a213ca6fd0b6baef71b1780fce5c0aadb8c`.
- PR75 manager head `2e5b11948` passed CI `48168255835`, locale
  `48168255614`, 304 frontend files / 4558 tests, and Playwright 26/26 with
  zero flaky/skipped. Final database logs now recovered: Atomic/Guards pass on
  SQLite 3.50.4, MySQL 8.4.13 and PostgreSQL 16.16. Actual tested merge
  `bac065086` has parents `76d1dc1de` and `2e5b11948`; this corrects the prior
  report's parent attribution. It merged as `1b00bfcbe2565a2f3f456eb786d1ad6878c50349`.
- Full independent acceptance is in `ui-acceptance/final-acceptance.md` under
  the snapshot directory. Both product trees were clean before merge.
- Homepage release `48215159273` is running; manager release `48215804279`
  is queued. Published-source and live-node state remain separate observations.
- Earlier user-statistics release `48152410300` succeeded at `b0aa9ee2a`.
  Historical Key-name release `48146474374` remains failed; the later successful
  statistics release includes that source.

Current owners after recovery (all four Pi were verified working):

| Owner | Scope | State / next gate |
| --- | --- | --- |
| Pi p2 | PR73 raw-log three-file fix, read-only independent review | Existing source released; review before commit and real DB rerun |
| Pi p3 | PR77 API instance cards | Repair actual frontend failures and apply source-bound hosted format; root owns Git |
| Pi p4 | PR76 routing/priority | Finish partial visibility/polling changes, six failing tests and TypeScript errors |
| Pi p5 | Subscription-code WIP | Verify GORM NULL-scan review claims against implementation, fix only demonstrated defects |
| Native key_concurrency_review | PR67 released residual source | Fix confirmed single-Key form/test/lint defects; add missing hosted DB selectors |
| Root | Git, integration, final acceptance and release | PR74 needs current-main conflict resolution; PR70 all-green source still awaits integration |

p4/p5 prior sessions exceeded 100 assistant turns; their sessions and WIP were
preserved, `/new` issued, and `newapi/gpt-6.1-sol` / `max` restored before complete
redispatch. All product execution remains hosted in Actions. Source-only queues
still include model JSON, editable channel-test prompt and subscription admin.

## Supervisor pC recovery — 2026-12-09

This checkpoint supersedes prior intake snapshots. The user requested a careful
handoff from Codex `wAC:pB`, including the Pi conversations, and continuation of
the same approved task. New coordinator is `wAC:pC`, session
`01a25740-63f0-7731-907e-0db8cbd57a24`; the existing task was activated for this
session without creating another task. The user also requested closing pB after
recovery. `herdr pane close wAC:pB` returned `type: ok`; a fresh inventory contains
only coordinator pC and the four working Pi p2/p3/p4/p5 in this workspace.
The old manager-UX worker's transcript, implementation boundary and eleven dirty
paths were additionally captured in `manager-before-pane-close/`. Its app-server
thread still reports active, so it retains source ownership until a fresh final
handoff or a verified stopped state; no duplicate editor has been dispatched.

The final manual-checkin message in the old Codex session was explicitly
withdrawn by the user and is excluded from this repository's requirements.
The actual last product correction is R19: Fetch fills candidates, Add all uses
only those candidates plus explicit draft selections, and Save persists. R14-R18
remain scoped to the multi-Key management dialog, including optional individual
Name/Remark in Add and Batch add, preserved full-page position, page-size selector,
page-specific translations and a validated browser-wide status preference.

### Recovered evidence and live ownership

- Old Codex session `01a25552-653e-7b40-9370-6e745c73f4c0` ended with two
  `upstream_rejected` HTTP400 responses, then interruption. Its last recorded
  input was167535 tokens against a reported258400 window; six compactions exist.
  No recorded error explicitly identifies context exhaustion.
- Recovered the available 144-turn cleaned Codex dialogue and six retained
  summaries. Read the product instructions, current four Pi dialogues, their
  immediately preceding sessions, original four queues and durable feature
  handoffs. Codex reports 85 encrypted inter-agent
  payloads; missing plaintext is recovered from worker sessions/files, not invented.
- Evidence and staged/unstaged binary patches plus untracked files are preserved
  under `E:/MyNewProjects/Temp/new-api-codex-handoff-20261209/`. The snapshot covers
  ten dirty worktrees. Editors were live; refresh each owned diff before staging.
  Routing's220 status entries include its in-progress main merge.
- All four Pi received the pC coordination handoff and remained working. Existing
  model/thinking settings are `newapi/gpt-6.1-sol` / `max`; no session was reset
  merely for this handoff. All product execution remains GitHub Actions only.

| Owner | Current worktree under `E:/MyNewProjects/Temp/` | Actual remaining work |
| --- | --- | --- |
| p2 | `new-api-key-concurrency-20261208` | PR67 routing Key limit projection and single-Key concurrency controls; prior seven balance fixes committed34a8c11cc |
| p3 | `new-api-api-address-20261208` | Four-path overview instance-card source completion and real browser coverage |
| p4 | `new-api-routing-merge-20261207` | Preserve both sides of main merge after4353f81c4, including all eight routing E2E cases; existing feature-branch Git exception retained |
| p5 | `new-api-subscription-codes-20261208` | Complete existing48-path subscription-code source audit and precise release handoff |
| old native `key_manager_ux` | `new-api-key-manager-ux-20261209` | Still writing R14-R18; do not stage while owned; direct app-server messaging was rejected for multi-agent v2 |
| pC candidate checker | `new-api-key-model-candidates-20261209` | R19 five-path source released by old worker; independent review found a candidate/chip ambiguous browser locator and is fixing it |

### Verified PR and release state

- Main is `f5c177be06ce653dda95a7a783dc6ec3b1acb9ae`, merged Key Name PR66.
  Release48146474374 is running. Hidden-channel release48135297829 succeeded.
  No new production-version probe has been made by pC.
- PR71 head1d408f71a: CI48138056385 four jobs and locale48138056387 all SUCCESS;
  independent final source/hosted review passed, browser22/22, user-statistics
  matrix SQLite3.50.4/MySQL8.4.13/PostgreSQL16.16. Current main merge is compatible.
- PR70 head5810a9294: CI48140774100 and locale48140774129 all SUCCESS. Fresh
  GitHub mergeability is CONFLICTING after Name landed; integrate current main
  before another final-head gate. The old green run is not integration proof.
- PR72 head9bcecddb7: backend/frontend/Playwright/locales pass in48144690415,
  database still running. Six actual screenshots have now been inspected by pC's
  checker: light-theme header text/icons are dark over the dark glaze and need
  a default-homepage-only contrast correction. Other visual acceptance details
  are in `new-api-homepage-glaze-notes-20261209/review-current.md`.
- PR73 headaa086435a: backend/frontend/Playwright/locales/benchmark pass;
  database run48145759388 remains in progress, including required MySQL5.7.8.
- PR67 head34a8c11cc remains source WIP beyond that head; no current-head green
  check exists. Preserve p2's ownership until actual source release.

Retained source-only queues also include model-list JSON, channel test prompt and
subscription administration in their existing dirty worktrees. Remaining Key
groups/cost ratio, fingerprints, Fast tier and baseline work retain their original
queue ordering and acceptance. No old DONE marker is treated as delivered.

## Supervisor continuation — 2026-12-09 03:20 +08:00

This checkpoint supersedes prior status, retaining all original requirements.
The latest user focus is the public homepage; source delivery is not publication.

- Homepage correction is now draft PR #72. Source a1e29548e, main integration
  2ffcb9914, generated nine keys across seven locales 6e91fb857. Independent
  source review accepted2ffcb9914 and verified the actual reference shader,
  calendar months, requested copy removal and integrated Footer. Coarse/null
  WebGL/context-loss defects were fixed before commit; spec is synchronized.
  Current CI48140023681 has typecheck/lint success and formatting failure; tests
  are running before the complete hosted formatter artifact is uploaded. Root
  must apply that artifact, rerun gates and inspect the actual five screenshots
  with homepage_check before merge. Artifacts/reports: new-api-homepage-glaze-notes-20261209.
- #69 Hide/Unhide merged ascebcf406d820389111d0d6944bd274cf97ea0519 after
  all final-head gates succeeded. Release48135297829 is running (backend,
  frontend, browser successful; database still running). The clean detached
  worktree is recycled atARecyclerBin/new-api-channel-hidden-20261208; both
  branch refs removed. Redundant ready-event CI48135299797 was canceled.
- #66 all gates passed ond8c76594c; full final review report is written.
  Integrated newmain preserving both Name and Hide tests as3f378660c. Current
  CI48136945235: backend/frontend pass, browser/database pending. Must wait for
  this head; do not merge based only on older green evidence.
- #70 curly fixes220f5a6aa and main integrationbdc0762e5 passed typecheck/lint/
  all tests; CI48138075142 failed only two formatting wraps. Applied exact
  hosted artifact16204556522 and pushed5810a9294; new checks pending.
- #71 fixed exact raw NBSP assertionsb23c19b40, hosted format13cf652ec,
  scoped8keys×7artifact6967ede70, integratedmain1d408f71a. Independent full
  source review passed; CI48138056385 backend/frontend pass, DB/browser pending.
- #67 released10 diagnostic files committed/pushed0be063dd7. P2 still finishes
  the remaining7files (2balanceproduction+5tests); its report's RELEASED text
  preceded final live edits, so require an actual fresh handoff. Native
  key_diagnostic_complete performs independent full review while p2 finishes.
- Raw-log all source fixes released. Native homepage_glaze now owns final
  source sanity + exact21path commit/push/main integration in the raw-log
  worktree. This explicit Git exception is feature-branch only, not PR/main.
  Expected report raw-log-integration-final.md in the original routing notes.
- P3 continues overview API instance cards; P4 integrates combined model routing
  and priority, retaining all eight E2E scenarios. P5 finishes subscription codes.
  P2 and P5 were reset after102 and116 assistant turns respectively. Fresh
  sessions: p2 2026-12-08T19-14-36-393Z_01a25714-46e7-72c5-ac7b-5aeddf192dbc;
  p5 2026-12-08T19-10-26-553Z_01a25710-76f3-774b-adf9-571f82600305. Both were
  set tonewapi/gpt-6.1-sol + thinkingmax and fully redispatched from durable
  notes; all four Pi were freshly observedworking.

Keep all product execution hosted. Preserve unrelated untracked long-context
research. No refreshed production endpoint probe or new homepage release yet.

## Supervisor continuation — 2026-12-09 02:50 +08:00

This checkpoint supersedes the earlier progress tables. The task remains active;
old supervisor wAC:pA is closed and root is wAC:pB. Four Pi panes p2–p5 were
freshly observed working. Source completion, green CI, release and live deployment
are separate states.

- User rejected the released ceramic-disc homepage. Highest priority is the actual
  live-glaze reference at D:/azurekiln-company, kiln temperature/pointer/click,
  View models, calendar months, requested body copy removal and integrated footer.
  Preserve New API / QuantumNous attribution and custom homepage modes. Requirements
  R11–R13 and research/homepage-glaze-revision.md record the exact approved scope.
- Homepage implementer homepage_glaze owns new-api-homepage-glaze-20261209,
  branch feat/homepage-glaze-20261209 based on fbe1c8732. Actual hero/canvas/months/
  footer/generator code is written; tests and real hosted screenshots remain.
  homepage_check independently reviews source and later the screenshots. This
  correction has not been committed or released at this checkpoint.
- Main is fbe1c87327518f2ee7a862a67d8508ddfe20673e, the #53 routing repair merge.
  Its release 48114347746 succeeded: custom-20261209-fbe1c87. No new live probe
  follows the earlier observed custom-20261208-bb52c37 with site_started_at1779709775.
  Routing repairs do not combine the two interfaces.
- #69 Hide/Unhide head2a50fb5f576323e1c2ec1ebcc85602e7e687e752 is fully green:
  CI48123874228, locale48123874098. Tested merge91e53bad8 has parents mainfbe1
  and head2a50. Real row/card browser cases passed; 35 released/fresh migration
  phases use baselinebb52, repeated startup and relational/log topologies.
  Artifacts: new-api-channel-hidden-review-20261209/final-48123874228.
  Root is finalizing PR body/evidence before merge; no release claim yet.
- #66 Key names headd8c76594cb2482b1b0f0a30d2e0ed2697377c96b has backend/frontend/
  browser success in CI48125668629; database is pending. Native
  key_diagnostic_complete is writing final exact-head acceptance. Artifacts in
  new-api-pr66-review-20261208/final-48125668629. Single and multiple Key names
  remain unpublished.
- #70 prefix/A-Z/retained mapping final source review accepted2305390b0.
  CI48125648543 passed typecheck and 304 testfiles but found9 curly lint sites.
  Those plus the formatter-exposed guard were fixed and pushed as220f5a6aa;
  fresh checks pending. Seven-language generated additions are already applied.
- #71 user statistics draft head47b7c2b161d6868dde5c0ad153e3d6d37ee78829.
  CI48126368570 failed only the Russian NBSP matcher among tests. Reviewer fixed
  raw textContent assertions (locale/switch contract retained) and released the
  single test file. Root still owns commit/hosted format/locales/full acceptance.
  Locale artifact16195214834 is downloaded but not applied.
- #67 independent Key concurrency: native diagnostic10-file repair is released,
  uncommitted; p2 owns the remaining3-file balance admission repair. Preserve
  authoritative identity, enabledOnly=false recovery and strict after-grant
  validation. Commit released slices separately; main integration/full gates remain.
- Raw-log capacity reviewer released5 fixes: current-policy publication lock at
  actual deletion/maintenance, real save0-during-sweep regression, status0 retention,
  narrow race selector and RTL exact-argument correction. Report:
  new-api-key-routing-notes-20261206/raw-log-final-fixes.md. No hosted acceptance yet.

| Owner | Current responsibility |
| --- | --- |
| p2 | #67 remaining balance admission/queued identity repairs |
| p3 | Overview API compact instance/resource/line cards, fresh session18:07Z |
| p4 | Combine priority/routing; commit inherited WIP and integrate main preserving all8 E2E cases, fresh session18:28Z |
| p5 | Subscription codes actual admin-proof cleanup and final source audit, fresh session18:02Z |

All product checks/builds/generators/formatters/browsers/databases remain hosted in
GitHub Actions. Local work is source/Git/artifact handling. Preserve the unrelated
untracked .trellis/tasks/12-08-long-context-cpu/research/ directory.

Performance #65 remains the measured local-path4–7.5x result, not10000x or whole-site.
Its benchmark evidence remains new-api-codex-takeover-20261208/benchmark-a5e7473b4.

## Supervisor pB continuation — 2026-12-09 00:02 +08:00

This checkpoint supersedes all earlier progress tables. The task remains active.
The old supervisor wAC:pA is closed; current supervisor is wAC:pB.

- Homepage #68 merged as ca3c7a316. Final source/DB/browser checks and all five
  screenshots passed. Release run 48088531093 is entirely SUCCESS; published
  custom-20261208-ca3c7a3 at 2026-12-08T15:57:15Z. A fresh production status probe
  still returned custom-20261208-2405c53 and no site_started_at. Published release
  and actual deployment are therefore distinct. Its clean worktree was moved to
  ARecyclerBin/new-api-homepage-20261208; local and remote branches removed.
- #63 Key model scope + R8/R9 draft additions passed independent full review and
  every final-head check: CI 48089077473, locales 48089077551, head db2eaa380.
  Merged as bb52c377a at 2026-12-08T15:41:01Z. Release 48096563017 is running.
  Its clean worktree is detached at ARecyclerBin/new-api-key-model-scope-20261207;
  local and remote branches removed. Final review is review-pr63-final.md.
- #53 full source review passed. After #63 merged, root integrated it without
  conflicts as 00160c63b and pushed. CI 48096799773 is running (frontend/backend
  success; integration/browser pending). Older 48089095649 was canceled by the
  newer head and is not final acceptance. Final body still needs updating after
  current checks. Worktree new-api-routing-fixes-20261207 remains active.
- Channel Hide/Unhide source and independent review completed; feature commit
  76c75452c, main integration 4601ab686, draft PR #69. CI 48100454352 running;
  locale generation 48100454499 succeeded, source-bound artifacts not yet applied.
  Five server filters and desktop/mobile actions are implemented, but source is
  not released. Root owns artifacts/formatting/real DB/browser completion.
- #67 nine released fixtures committed e3e1ae52b. Root integrated main/#63 as
  b9433b8fe; conflicts retained both rate budgets, homepage/concurrency generator
  inputs and both manager test imports. CI 48099693572 running with formatting
  failures to collect. Native homepage_timestamp owns real typed-preview identity
  regression plus remaining actual fixture failures; this is not only a test bug.
- #66 Pi p4 owns single-Key Name entry completion, including actions for providers
  that cannot append allocations; old green dcf1d0206 does not satisfy full scope.
- Prefix/A-Z mapping source (18 files) was released by p3. Native homepage_frontend
  now reviews it against #63, including list-first scope and normalization/dedup.
  Its initial AddChannel data.id concern was withdrawn after source confirmed the
  single-create response retains both id and ids; do not reopen that false finding.

The user asked why Pi stopped. Live inspection found p2 done, p3/p4 idle after
source/review handoff; no 429/disconnection was present. Root had not promptly
assigned the next slices. All four were resumed and freshly observed working.
p3 and p5 exceeded 100 assistant turns, so root preserved all WIP, sent /new,
reselected newapi/gpt-6.1-sol + thinking max, then completely redispatched them.

| Owner | Current responsibility |
| --- | --- |
| wAC:p2 | raw-log capacity: repair four concrete review defects R1-R4; retain F1/F2 |
| wAC:p3 | existing user-statistics WIP; preserve usage-log behavior |
| wAC:p4 | #66 single-Key Name entry and existing regression/browser coverage |
| wAC:p5 | finish subscription redemption code WIP, actual filters/grants/migration/browser |
| native homepage_frontend | independent mapping-prefix/A-Z full review and narrow fixes |
| native homepage_timestamp | #67 diagnostic identity/typed preview and actual fixture failures |
| root | #69 hosted artifacts and CI, #53 integration gates, release tracking and Git |

New p3 session: 2026-12-08T15-37-11-404Z_01a2564d-39e9-70a2-9ebe-fecad9d86ed9.
New p5 session: 2026-12-08T15-37-11-748Z_01a2564d-3b40-774b-adf9-571a0364b48e.
Full dispatches and handoffs remain in new-api-key-routing-notes-20261206.
Channel source/review/PR notes are in new-api-homepage-review-20261208/notes.
All product execution stays on GitHub Actions. No task archive or completion claim.

## Supervisor pB delivery checkpoint — 2026-12-08 22:15 +08:00

This checkpoint supersedes older progress and ownership tables below. The task
remains in progress. Current main is ee0010dce; old Codex pane wAC:pA is closed.

- Published and freshly observed through GET /api/status:
  custom-20261208-2405c53, source 2405c53df, release run 48030088487 success.
  PRs #56 and #61 are merged but are not in that published version. The latest
  release attempt for c36af65df (48035255578) failed its browser job.
- Homepage #68: head a83f9de17, CI 48064746490 has all four gates successful.
  Tested merge bc8a67af6a5aa69dbf26ccb915aa8dac1d6d4e32 has parents ee0010dce
  and a83f9de17. TestGetStatusSiteStartedAtDatabaseMatrix passed on SQLite
  3.50.4, MySQL 8.4.13 and PostgreSQL 16.16, including the dedicated selector.
  Seven-language reviewed generator output is committed (14 keys per language).
  Native homepage_check owns the final full-scope and five-screenshot review;
  root owns PR update, merge and release. Worktree new-api-homepage-20261208.
- #53: head fb914db06; CI 48070565814 all success. The real browser suite now
  covers desktop and mobile, installs a fictional provider through the actual
  plugin API, and retains the strict per-page read budget. Tested merge
  6e0dfc21739d04b6d0585f69ec06a77921f411c3 has parents ee0010dce and fb914db06.
- #63: head 4b3ca4707; CI 48069990461 and locale generation all success.
  Tested merge bd452ba8ef5075cd7ac8595f80d1d733a13e4ef9 has parents ee0010dce
  and 4b3ca4707. The shared-IP browser failure was the global API bucket,
  not the already-corrected critical bucket. Test-only GLOBAL_API_RATE_LIMIT
  2000 is commit 4350a9603 on #53 and 4b3ca4707 on #63; production defaults
  remain 360 per 180 seconds. Final review/merge remains required.
- #66: old head dcf1d0206 passed CI 48037155079, but independent review found
  single-Key channels lacked the required Name view/edit/clear entry. Pi p4
  now owns the narrow three-file repair and regression, so do not merge old green.
- #67: root committed disabled-switch matcher 2e9d2a296 and composite-primary
  migration-probe repair a9eb8203a. Native homepage_timestamp owns nine backend
  fixture files and is finishing namespace/cleanup review; do not stage its WIP
  before its handoff. Current run 48076671801 is not acceptance of dirty fixtures.
- Channel Hide/Unhide is not delivered. Native homepage_frontend owns the entire
  approved queue-p3 item 1d in new-api-channel-hidden-20261208, fast-forwarded
  to ee0010dce. Hidden only affects management visibility, preserving routing,
  enabled state, testing and billing; five filters and real pagination are required.

The four Pi were idle because the prior coordinator dispatch explicitly said to
wait after handoff. All four were resumed with newapi/gpt-6.1-sol, thinking max;
a fresh inventory now reports all working. Current ownership:

| Owner | Worktree / responsibility |
| --- | --- |
| wAC:p2 | new-api-raw-log-capacity-20261206, independent complete source review |
| wAC:p3 | new-api-model-mapping-prefix-20261208, approved prefix/conflict/preservation/A-Z slice |
| wAC:p4 | new-api-key-name-20261208, single-Key Name UI and existing tests/E2E |
| wAC:p5 | new-api-subscription-codes-20261208, approved subscription redemption codes |

Raw-log capacity source has been released: 19 dirty paths, including the 16
inherited WIP paths. New capacity option stays distinct from the released capture
limit. Root integrates main after p2 review, preserves both conflict intents, and
applies hosted locale artifacts before final CI. Other source-only handoffs still
await integration: model-list JSON, editable test prompt, routing consolidation,
and subscription administration. None is a release claim.

Dispatches and source handoffs are under
E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/. Homepage evidence is
under new-api-homepage-review-20261208; #67 failure evidence is under
new-api-pr67-review-20261208. Released p4 pr66-* artifacts were moved intact
under new-api-pr66-review-20261208; no files were deleted. All product execution
remains on GitHub Actions. Root alone owns Git mutations and release decisions.

## Supervisor pB takeover — 2026-12-08 (current)

This section supersedes the earlier intake snapshots below. The user requested
handoff from the old Codex, reading Trellis, and closing the old pane only after
recovery. The existing approved task is active for session
`01a25552-653e-7b40-9370-6e745c73f4c0`; no new task was created.

### Supervisor and preserved evidence

- New coordinator: `wAC:pB`; old supervisor: `wAC:pA`, session
  `01a2545c-778b-74d1-bc3c-0a36711823f0`. Live inventory establishes these IDs;
  inherited `HERDR_WORKSPACE_ID=w9P` / `HERDR_PANE_ID=w9P:p1` are stale.
- The old supervisor was idle. Its last two failed turns report upstream stream
  disconnection (request IDs ending `d9d6tzpjuLYK` and `d9d6cCA6E1TW`), followed
  by an interrupted turn. These records do not identify a context-limit error.
- The final pane, last retained compaction, worktree inventory, and binary
  staged/unstaged patches plus untracked files from eight dirty worktrees are
  preserved under
  `E:/MyNewProjects/Temp/new-api-codex-pB-takeover-20261208/`.
  `uncommitted-manifest.json` records 111 status entries at capture time;
  p3 was still editing its own worktree, so refresh its final diff at handoff.
- Source recovery used the existing Trellis artifacts, original queue files,
  retained Codex session, three final native-worker sessions, actual worktree
  state and GitHub checks.
- Closure completed: `herdr pane close wAC:pA` returned `type: ok`. The next live
  inventory contains only coordinator `wAC:pB` and Pi `wAC:p2` / `p3` / `p4` / `p5`.
  All four Pi sessions and their worktrees were retained.

### Verified integration state

Main is `c36af65df9b94adb523f3a3ca2a61ebdf90cc74f`. PRs #64 (browser
infrastructure), #65 (long-context performance), #62 (referral switch), #56
(code details) and #61 (announcement reads/likes) have merged. Their five
worktrees are detached in `E:/MyNewProjects/Temp/ARecyclerBin/`; their feature
branches were removed by the previous coordinator. Other historical branches
and unfinished worktrees remain and require individual preservation checks.

| PR | Head at takeover | Actual latest checks | Next gate |
| --- | --- | --- | --- |
| #66 Key names | `dcf1d0206caed18b49a7fbe04ac59f656e3867b4` | All four checks successful, run `48037155079` | Reconcile final review/evidence, then integrate under the existing approval |
| #63 Key model scope and draft additions | `f27eb137dc1365feade62a89f4ad53cacfba4a17` | Backend/frontend/locales passed; browser failed; integration running, run `48039236040` | Read actual browser failure and finish final-head checks |
| #67 Independent Key concurrency | `a18ac1b11409d4cd249cadf5e19bd28e4de0fe79` | Backend/frontend failed; browser skipped; integration running, run `48039890508` | Resume eight dirty files and missing fixtures; hosted formatting, full matrix and independent review |
| #53 Model routing fixes | `d1f9e084db658af9a58a433e08ad4f08dfd057bc` | Backend passed; frontend/integration running, run `48045693722` | Collect final-head CI and real browser results; do not reuse earlier-head green as final proof |

Main release run `48035255578` was still running, but its Playwright job
`147397762299` had already failed. Release `48030088487` for `2405c53df` succeeded.
The previous supervisor's live-version observation is historical; pB did not
perform a new production probe during intake. Merge, release and deployment
remain separate observations.

### Unfinished priority ownership

The #67 worktree is `E:/MyNewProjects/Temp/new-api-key-concurrency-20261208`.
It has eight dirty tracked files, all preserved without staging:

- Root migration probe: `.github/scripts/released_migration_probe.go` fixes
  primary-key handling for channel/composite-key capacity tables. Review and
  commit separately after checking the actual diff.
- Runtime fixtures: `controller/channel_authz_test.go`,
  `controller/channel_pin_retry_test.go`, `controller/responses_websocket_test.go`,
  `router/relay_router_test.go`, `service/channel_capacity_test.go`,
  `service/provider_plugin_test.go`.
- Diagnostics fixture: `controller/channel_task_plugin_bind_test.go`.

The previous dispatch additionally assigned missing capacity tables/drain cleanup
in `controller/model_list_test.go`, and diagnostics/billing fixture corrections
in `controller/channel_billing_test.go` and `controller/channel_plugin_gaps_test.go`.
These files were not dirty at intake: inspect before treating those repairs as done.

Native workers `capacity_runtime_final`
(`01a2553e-918a-7ea3-ae49-5bbf028d07c3`) and `capacity_diagnostics_final`
(`01a2553e-c89e-70c0-b5c7-2350457aff61`) both failed with upstream disconnections
after initial reads. They did not deliver final verification.
`routing_final` (`01a2553e-f59d-79f2-89ec-c591cf4754e9`) was still monitoring #53;
its current evidence is in
`E:/MyNewProjects/Temp/new-api-routing-final-20261208/pr53-body.md` and its retained
session. Direct app-server input to this old native worker was rejected as
unsupported for multi-agent v2; do not assume a handoff message reached it.

Preserve the existing Key pool contract: null inherits shared channel N, zero is
independent unlimited, positive limits are independent pools. A live owner's TTL
expiry is not proof of drain. All product tests/builds/formatters/generators remain
hosted in GitHub Actions under the inherited queue contract.

### Retained Pi handoffs

All four panes remain in this workspace and display `gpt-6.1-sol / max`.

| Pane | Owned worktree under `E:/MyNewProjects/Temp/` | Observed state |
| --- | --- | --- |
| p2 | `new-api-routing-merge-20261207` | Source handoff complete; 24 status entries; main integration and hosted acceptance pending. Note `pi-routing-merge.md` |
| p3 | `new-api-model-json-20261208` | Still editing Picker/JSON comma validation and regressions; 14 status entries at capture; await its final handoff |
| p4 | `new-api-test-prompt-20261208` | Source handoff complete; 19 status entries including inherited locale work; main integration and hosted checks pending. Note `pi-channel-test-prompt.md` |
| p5 | `new-api-subscription-admin-20261208` | Browser source handoff complete; 23 status entries including earlier backend/frontend WIP; shared-helper integration and hosted acceptance pending |

Also preserve raw-log-capacity (16 status entries), user-statistics (6), and root
tokenizer research (1). The original queue files in
`E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/` remain the source for
the broader backlog. Source-only completion never implies passing CI or delivery.

## Codex supervisor handoff — 2026-12-08

- The user authorized this session to take over the stopped Codex and close its pane after recovering the handoff. Live inventory identifies old supervisor `wAC:p9` (idle), new supervisor `wAC:pA`, and retained Pi panes `wAC:p2` through `wAC:p5`. The old session ended after three upstream failures and an interrupted turn. Its final pane is preserved at `E:/MyNewProjects/Temp/new-api-codex-takeover-20261208/old-codex-final-pane.txt`.
- Recovered original queue files, all five open intake PRs, new PRs #64/#65, existing dirty worktrees, parent/child task artifacts and old native-agent ownership. The four Pi panes are idle: p2/p3/p5 were told to wait; p4 completed the five #53 source repairs and released that slice in `pi-routing-fixes.md`. No in-flight source editor remains in those panes.
- #65 at `778b1d6f4` has all four checks successful (CI `47988881306`, benchmark `47988881377`); five uncommitted tokenizer/workflow dependency files remain in its worktree and require fresh independent review before commit. #63 and #56 have all three checks successful. #61 has its three checks successful, with browser/final acceptance still separate. #53 has nine modified tracked files and a browser spec awaiting review/commit.
- #64 and #62 fail before browser tests run: Playwright 1.57.0 cannot install Chromium on the Ubuntu 26.04 runner. Runs `47992222671` and `47992663383` contain the exact failure. New native `repair_e2e` owns the narrow #64 infrastructure correction; root owns propagation and all Git mutations.
- The user specifically asked about additive Key concurrency. It is not implemented in released `custom-20261208-a9de731`: admission and queued admission still use the shared channel ceiling. Existing per-Key counters and queued/WebSocket attribution are distinct from independent Key limits. The requested contract remains shared N plus independent positive Key pools, explicit Key zero unlimited, unset Key using shared N. This unfinished slice is now a takeover priority.
- Published main is `a9de731bd31c526a7d84e27b9b63ad26b1e272da`; release run `47986734737` succeeded. Release evidence does not by itself establish the running node version.

## Execution update — 2026-12-08

- Superseding deployment fact: the user now runs a single 2-core/2-GB node, with roughly ten concurrent long-context requests. The old five-node topology is historical. User requested immediate performance work; active child `.trellis/tasks/12-08-long-context-cpu` owns the dedicated `perf/long-context-cpu-20261208` branch. A public `/api/status` probe returned `custom-20261208-4e05238`.
- Pi retry correction is installed at `C:/Users/lichengyu/.pi/agent/extensions/newapi-upstream-retry.ts` (SHA256 `E2806C6F9BFB6019D062C7176768EA6AEAA98EA612ABE6E389DCDFF1C4B82EF3`). All four panes completed `/reload`. Native classifier fixture and independent review passed; live p5 showed the Chinese temporary-unavailable error followed by `Retrying (5/20)`, and p2 showed `Retrying (6/20)`. Retry remains capped at 20, with 2-second exponential backoff capped at 60 seconds. Explicit 403 rejection, quota/auth failures and aborts are unchanged. Raw fixture/artifacts stay under `E:/MyNewProjects/Temp/new-api-pi-retry-20261208/`.
- The observed `Aborted after 1 retry attempt` (p3) and `Aborted after 3 retry attempts` (p5) were caused by root pressing Escape to safely reload, not by a three-attempt configured limit. p4 was reloaded once it stopped on the same Chinese error, then resumed only its existing #53 slice.
- #56 correction passed independent review, committed/pushed as `ac5fc8566d32d93fedd434ed47d3a8f34037e151`, run `47984677863`.
- #63 tests-only follow-up `f176bf7b85976378e46b6b0a5cd2bf95ab9dba09`, run `47983511361`, confirms the new frontend regression at `multi-key-manage-dialog.test.tsx:1329`: All models becomes unchecked after saving a mapping. Check-run annotations `147198401032` contain the exact failure; 4421 tests passed and this one failed. Production correction is authorized. Backend passed at this head; full integration is still running.
- Release run `47978953360` completed successfully for source `4e0523804ef990bb9cac15479b25cd3675a2bd37`, including both image architectures and all download assets. Later documentation commits have their own queued release runs.

- User approved execution with “光速下去做”; `task.py start` set the task to `in_progress`. Claude/Kiro panes remain closed.
- #63's executed red assertions were recovered from completed run `47974691465`, including stale-all budget admission, list-free additive discovery and model sync. Full raw log is outside the repository at `E:/MyNewProjects/Temp/new-api-takeover-20261208/ci-47974691465-failed.log`.
- Native checker accepted the three pending backend production files. Root committed and pushed `48b21384301531da1b778128a3d87bf0d8433e95` (`fix(channels): preserve key scope during model discovery`); run `47982801965` started. CI completion remains pending.
- The same checker found a frontend regression: saving a mapping on a list-free all-mode Key adds the alias to the still-open model editor and changes it into an owned list. Tests-first correction is owned by native `review_key_scope`, including explicit three-database execution of `TestChannelAllocationsMappedModelScope`.
- #56's old CI proves the desktop selection node remounts; native `fix_code_details` finished a two-file correction with retained-node/focus/Space regressions. Independent review, commit and hosted verification remain pending.
- #53's independent review identified five bugs: missing channel provider for the edit drawer, missing allocation mapping-mode projection, supplier-list truncation, missing metadata pattern matching and offscreen polling volume. Pi p4 owns these repairs in its original worktree.
- #61 and #62 have all three CI checks successful at their intake heads. Independent final reviews and browser acceptance are still required.
- Native `finish_e2e` owns `new-api-e2e-20261208` and the independent Playwright CI job. Shared helper exports are `loginAsRoot(page)`, `loginAs(page, username, password)` and `apiRequest<T>(page, path, options?)`; API mutations are never retried by that helper. Pi p2/p3 have released the infrastructure/#56 worktrees and are waiting.
- User additionally requested fixing Pi's immediate stop on “上游服务商暂时不可用”. Installed Pi is 1.8.0; configured retry budget is already 20, with 2-second initial delay and 60-second cap. The native classifier only recognizes specific error text, so this Chinese error bypasses retries. Native `fix_code_details` owns a candidate extension in `E:/MyNewProjects/Temp/new-api-pi-retry-20261208`; root owns review/installation/reload. Permission, credit and invalid-request errors remain outside this correction.

## Source records

Source folder: `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/`.

- `HANDOFF-to-wAC.md`: historical original requirements 1–26, source briefs and previous integration rules.
- `queue-p2.md`, `queue-p3.md`, `queue-p4.md`, `queue-p5.md`: current ordered assignments; p3 item 1d is Kiro's channel-hiding addition.
- `pi-rules.md`: historical Pi quality, tests-first and Playwright contract. Its no-Trellis rule belongs to the previous session; the user approved this new task on 2026-12-08.
- `pi-key-model-scope.md`: #63 exact follow-up tests, three-file implementation handoff and main-integration notes.
- `pi-e2e-infra.md`: infrastructure step 1 only is complete; source presence does not prove runnable browser coverage.
- `pi-model-list-json.md`: source work marked DONE; pending verification remains distinct.
- `pi-raw-log-rename.md`: source progress, source conflicts, locale blocker and required database selectors.
- `watch-kiro.sh` and `watch-low.sh`: old monitor scripts. No new-api watcher process was present at intake; no replacement was launched by Codex.

Claude session: `bdac5e4a-3d33-4e91-aaf8-24f390a426f7`, recovered through `trellis mem`. Final Kiro and Claude pane snapshots are local artifacts under `E:/MyNewProjects/Temp/new-api-takeover-20261208/` (`kiro-final-handoff.txt`, `claude-final-state.txt`); they are not committed runtime logs.

## Supervisors and Git baseline

### Delivery checkpoint — 2026-12-09 15:03 +08:00

- PR77 final head1f4924d736ec698d0f265623cc6599b0e62a4810 passed every job in CI48242800727. The independently reviewed source and three actual desktop/tablet/mobile screenshots were accepted. Frontend4562 tests and Playwright27/27 passed, with no skipped/flaky/retried browser cases. PR77 merged as a274c626cbbe6963c65745f688ff41eb66342d22; release48248654187 is pending behind PR74 release48243829304. Neither release is claimed successful here.
- User addition R20 removes the homepage's bottom pointer hint and its non-pointer fallback only. p5 owns web/src/features/home/components/kiln-home.tsx in E:/MyNewProjects/Temp/new-api-homepage-hint-20261209, branch fix/homepage-interaction-hint-20261209. Source handoff is homepage-hint-removal.md in the external takeover snapshot. p5 then resumes PR70 integration review and PR73's minimum-MySQL packet configuration fix.
- p2/p3/p4 retain PR78 CI repairs, PR67 merge integration and PR76 routing fixes respectively. All four Pi are working in the preserved sessions on newapi/gpt-6.1-sol with max thinking. At15:02 the last successful actual contexts were p2 94469, p3 61424, p4 91756 and p5 557937 tokens; they are still loading toward the600000-token edit gate. Terminal cumulative counters are not used as current context evidence.

- Codex is `wAC:p9`. The inherited environment pointed to an obsolete `w9P` ID; live discovery established workspace `wAC` and the actual pane IDs.
- User explicitly requested closing Claude `wAC:p7` and Kiro `wAC:p8` after handoff. Both close commands returned `type: ok`; a fresh inventory contains only Codex and p2/p3/p4/p5 in this workspace.
- Kiro's last response explicitly releases supervision and reports no remaining monitor. Claude was interrupted at an empty prompt.
- Original main `0029006ec` was clean. `git fetch origin` followed by `git merge --ff-only --quiet origin/main` advanced it to `3daac17130ddb2e1d271b14395dcd5181324064f`.
- Release run `47905580324` succeeded for that commit. This is release-workflow evidence, not a fresh production version probe.

## Open PR snapshot

Observed during intake; refresh before acting.

| PR | Head | Verified state | Next gate |
| --- | --- | --- | --- |
| #63 Key-owned model lists | `037a63166ab181629afd88d6890b167c57319f67` | Backend failed, frontend passed, integration running; run `47974691465`, backend job `147169082877` | Verify exact red assertions, review/push three pending production files, full CI and review/browser acceptance |
| #62 Referral card switch | `b797f800f7b2efdbc702eb211de8f5eb4e8a0109` | Three checks passed; run `47904435331` | Independent review and remaining browser acceptance |
| #61 Announcement reads/likes | `dc05c081935f60fa86847b29ec9be859034a2a7b` | Backend and frontend passed; integration running; run `47975783661` | Final integration result, independent review and browser acceptance |
| #56 Code details | `50248d0b4500c15479225afe2ae8d87271b218c5` | Backend/integration passed; frontend failed; run `47904733016` | Invitation checkbox repair, final checks and review/browser acceptance |
| #53 Model routing fixes | `d426e417337a2cf4caf452c0767e7eb46c6a78b3` | Three checks passed; run `47896091552` | p4's actionable review and remaining browser acceptance |

#63 worktree: `E:/MyNewProjects/Temp/new-api-key-model-scope-20261207`. `git status` shows exactly three modified production files: `controller/channel_key_allocations.go`, `controller/channel_model_sync.go`, `model/channel_budget.go`. The follow-up test-only commit is already pushed. The expected regressions are `TestMultiKeyModelSyncPreviewAndApply`, `TestKeyDiscoveryAdditionsPreserveMappingAndSiblingScope/add models preserves list-free all scope`, and `TestChannelAllocationsMappedModelScope/.../owned list with stale all mode stays fenced at budget admission`. Kiro did not inspect their final failed logs; neither does a generic job failure establish those identities.

## Current assignment map

All paths below are under `E:/MyNewProjects/Temp/`. Existing worktrees and their dirty files belong to the listed Pi until released.

| Pi | Current slice | Worktree | Remaining queue |
| --- | --- | --- | --- |
| `wAC:p2` | Shared browser infrastructure, helpers after step 1 | `new-api-e2e-20261208` | `new-api-test-prompt-20261208`; `new-api-homepage-20261208`; Fast-tier passthrough; performance baseline |
| `wAC:p3` | Model JSON finishing work, then #56 checkbox | `new-api-model-json-20261208`; `new-api-code-details-20261207` | `new-api-model-mapping-prefix-20261208`; `new-api-channel-hidden-20261208`; `new-api-user-stats-20261208`; `new-api-api-address-20261208`; Key interaction checks; blocked-word presentation |
| `wAC:p4` | Review #53 | `new-api-routing-fixes-20261207` (read-only review) | Reviews #56/#61/#62; `new-api-routing-merge-20261207`; `new-api-key-policy-20261207` and `new-api-key-cost-ratio-20261207`; `new-api-fingerprint-ui-20261207`; user fingerprint testing |
| `wAC:p5` | Subscription redemption codes after #63 source handoff | `new-api-subscription-codes-20261208` | Browser cases for `new-api-subscription-admin-20261208`, #61 and #63; `new-api-raw-log-capacity-20261206` locale/browser integration |

Queue labels are scheduling evidence; verify current files and completed notes before marking a deliverable done. The Pi screens showed upstream connection errors during intake; all four panes were retained, not restarted. The initial browser helper contract names `loginAsRoot(page)` but the API helper exports have not been published in the inspected note.

## Preserved product decisions

- Key-owned model lists remain authoritative even when all current models are selected. An explicit list-free all-model Key keeps its prior additive discovery behavior.
- Prefix mapping converts names such as `google/gemma-3-12b-it` into public short names with mapping to the original upstream ID; conflict preview and explicit save remain required. Removing/renaming a model must not silently delete mappings. Sorting changes row order only.
- Channel hiding uses the requested All/Enabled/Disabled/Hidden/Not hidden filters. The inherited plan treats hidden as presentation state, independent of forwarding and enabled state; preserve this boundary in final plan review.
- Routing consolidation must first retain All Groups, weighted equal-priority tiers and editing/resetting overrides before retiring the old tab.
- Key cost ratio affects channel/Key cost budgets, never the user's debit; missing means 1, explicit zero means free cost.
- Raw-log capacity uses a new option key; the old per-request capture key retains its meaning across mixed versions and rollback.
- Historical completed changes and old archive branches require comparison against main; do not merge an archive wholesale.

## Outstanding evidence, not user questions

Exact #63 failure identities come from its completed logs. Browser helper availability comes from p2's worktree and published exports. PR readiness comes from final-head checks plus independent review. Retired branch/worktree cleanup comes after per-branch integration/preservation checks. These checks are owned by the coordinator and assigned implementers, not delegated to the user to investigate.

## Priority update — homepage and multi-Key manager, 2026-12-09

The user explicitly prioritized the corrected default homepage and existing multi-Key manager. Keep the other inherited queues owned and active; they do not replace this priority.

- PR71 merged at b0aa9ee2a25e47b734a9a1d3f2c2377d7a907798 after head1d408f71a passed CI48138056385 and locale48138056387. Playwright22/22 and SQLite3.50.4/MySQL8.4.13/PostgreSQL16.16 accepted. Local/remote feature branches removed; clean detached worktree moved into E:/MyNewProjects/Temp/ARecyclerBin/new-api-user-stats-20261208. Release48152410300 remains pending behind Name release48146474374; no live-deployment claim.
- Homepage PR72 head9bcecddb7 passed all CI48144690415 and locale48144690416 jobs. Actual screenshots exposed light-theme Header contrast over the dark glaze. Native homepage_handoff_check owns the narrow default-home-only ancestor/token correction and regression; shared Header and custom modes stay unchanged. New final-head screenshots and CI required before merge.
- R19 candidate source committed43058c3c1; independently reviewed main integration committed0e9ac692d49bb2acab291877a516a06b2d63f0fb. Draft PR74 created. CI48153589368 running; locale48153589364 success. Artifact source e845122af39b7f3c4d767db9f6c6ebef49749578 includes unrelated historical keys, so candidate_handoff_check owns extracting only the Fetch from channel hunks across seven locales.
- Old key_manager_ux native worker completed and is idle after pane closure. Its11 paths are explicitly released in E:/MyNewProjects/Temp/new-api-key-manager-ux-notes-20261209/implementation.md. Native mapping_handoff_check now owns full R14-R18 source review and narrow fixes in that worktree; root retains Git/CI. PR70 conflict remains recorded and untouched while manager takes priority.
- Fresh herdr inventory retains coordinator wAC:pC plus working Pi p2/p3/p4/p5. Closed old wAC:pB is absent. The withdrawn manual-checkin message remains excluded.

## Execution checkpoint — 2026-12-09

- Coordinator remains wAC:pC. Homepage and multi-Key manager remain the first delivery priorities. All product execution stays in GitHub Actions. The old Codex pane is closed; its withdrawn last message has no task effect.
- PR72 headc022b9397 adds settled-opacity assertions before the mobile-menu screenshot, retaining the reduced-motion scenario. Its parent5152a5333 contains the default-home-only light-navigation correction and current main; CI48159098788 frontend/backend/Playwright passed while database remained in progress. Seven actual screenshots were inspected. Desktop/Chinese/mobile/touch navigation contrast is corrected; the prior mobile-menu capture was an unfinished staggered transition. New exact-head checks and final screenshot review remain.
- PR75 source83b4ad5f2 and reviewed main mergee60911a4d implement R14-R18. CI48157843201 exposed three inaccessible Name editors from duplicate Add field IDs, an unintended legacy append-conflict change, a boundary-input timeout, lint and formatting. Fixcd32932a3 restores legacy unannotated conflict close/reset while annotated/batch drafts survive; Add field IDs are distinct, boundary input uses paste with exact-value assertion, and hosted formatter output is applied. Head497253355 adds exactly Keys per page in seven locales from source-bound artifact16214121582. CI48164875416 pending/running; locale48164875214 success. No manager browser or final database acceptance is claimed yet.
- PR74 headfce731fdc retains the R19 candidate behavior after hosted formatting. Earliercae7b55af frontend/backend passed; Playwright25/26 exposed a test expecting draft order where existing persistence sorts models. The new head corrects only persisted-order expectation, retains exact draft order, and adds two candidate screenshots. CI48161692050 is in progress; locale48161692141 success. Native candidate_final_acceptance owns final artifacts and counts.
- PR70 reviewed current-main integration60028ea6a preserves decoded mapping plus Key Name and both translation blocks. CI48158226931 frontend/backend/Playwright success; database job still in progress. Browser27/27 passed with zero flaky/unexpected/skipped; both mapping scenarios passed. Report source2b94c10b has verified parentsdd740b253 and60028ea6a. Hold integration until final database acceptance and priority coordination.
- Routing source84895f573 was released by p4. Root restored the omitted priority handoff in64aa8757b and opened draft PR76. CI48161882308 runs; locale48161882646 success. Independent review found priority concurrency sampling remains active in offscreen expanded cards with distinct channel sets. Pi p4 owns narrow existing-active/visibility propagation and existing regression/E2E corrections; all eight browser instances and editor Undo/state must remain.
- API instance cards: p3 released exactly four paths in new-api-api-address-20261208 at basefbe1c8732; source note pi-api-address-cards.md includes exact contracts. Main integration, independent review and all hosted checks remain. p3 exceeded100turns after release, was preserved/reset, and now performs a read-only PR75 review.
- p2 exceeded100turns; preserved session/diff and reset before continuing its existing seven-file PR67 routing-denominator/single-Key-editor correction. p5 likewise reset after118turns with48paths preserved; it continues subscription-code RowModel and remaining source fixes. No files were discarded. Current snapshots are under E:/MyNewProjects/Temp/new-api-codex-handoff-20261209/.
- Raw-log PR73 headaa086435a is blocked by actual database failures in CI48145759388, including ClickHouse capacity/retention and MySQL5.7.8 syntax. Exact log: new-api-key-routing-notes-20261206/raw-log-48145759388-failed.log. p5 handles this after subscription source release; no simultaneous tree editing.
- Release48152410300 for user-statistics mergeb0aa9ee2a passed all four validation jobs and is building amd64/arm64 images. Earlier Name release48146474374 published its image but failed draft-release creation with HTTP403. Exact tagcustom-20261209-f5c177b was pushed and failed jobs requeued; rerun remains pending behind the current release. Neither tag creation nor image publication establishes live deployment.

## Live delivery checkpoint — 2026-12-09 08:40 UTC

- Coordinator is wAC:pD. User explicitly required continued execution after a status answer; do not treat a progress summary or dispatch as task completion. Keep supervising source release, final-head Actions, merge and publication. Check actual Pi output before retrying; working alone is not delivery evidence.
- PR77 merged a274c626cbbe6963c65745f688ff41eb66342d22. Release48248654187 is now completed/success: all four validation jobs, amd64/arm64 images, manifest publication and Linux/macOS/Windows download publication passed. Published release custom-20261209-a274c62 targets that SHA and has ten download/checksum assets. This is publication evidence; no live deployment version was probed. PR74 release48243829304 also succeeded.
- PR79 source649002c1b918261878f7b3ffc6d9df513ef4d51f includes pointer-hint removalf926abefe, kiln labels removalec4f016ab and bold public navigation649002c1b. Pi p3 released two exact TSX paths; p4 owns independent source review, root owns CI48260983338 and final screenshots. Historical f926abefe CI48253156253 passed all jobs but does not validate the later changes.
- PR76 source fixc1451a709a951b3c350e47776bad1446e0d78e0c preserves All Groups, weighted priorities, editing/reset/Undo, redirects and all eight browser instances. Main integratione7502cfb7 is pushed; the sole merge conflict was an appended Trellis checkpoint, preserved in full. New-source checks remain pending. p4 has released its seven paths.
- PR78 backend fixes0d3a3a6ee are pushed: pointer map-batch scan, PostgreSQL-compatible consumed-code status guard and an explicitly disabled fixture. p2 retains six frontend/E2E paths for type/lint/focus corrections. Historical failed CI48241929027 remains red evidence; do not call the repaired source tested until final-head hosted execution passes.
- PR67 p3 retains current no-commit merge: source marker scan found zero markers among sixteen unresolved-index paths; semantic RELEASED report is still required before root stages the merge. PR70 p5 retains no-commit main integration and must release its final review before root commits. PR73 waits on its narrow MySQL5.7.8 test-container packet-limit correction after p5's mapping handoff; the failed run48242167748 must rerun without weakening fixtures or physical-reclamation assertions.
- After homepage independent review, p4 proceeds directly to preserved model-list JSON WIP. Channel test prompt, subscription administration, fingerprint UI, Key groups, Key cost ratio and original deferred queues remain incomplete. Source-DONE reports are not CI or publication acceptance.
- Current external reports, recovery sessions and prompts live under E:/MyNewProjects/Temp/new-api-codex-takeover-20261209. Preserve root untracked .trellis/tasks/12-08-long-context-cpu/research/. Pi workspaces are not closed while they own work.

## Live delivery checkpoint — 2026-12-09 15:10 UTC

This section supersedes historical status above. The task remains in progress;
dispatch, RELEASED reports and progress replies do not complete the inherited queue.
Root owns Git/PR/Actions and must continue through exact-head checks, independent
review, real screenshots, three-database evidence, merge and release. All product
execution remains hosted. Current reports and session backups are in
`E:/MyNewProjects/Temp/new-api-codex-pf-handoff-20261209/`.

- Main is `34eee3955fbb0a1317a45dc251b6ef0213caef5f`; release48317683745 now has
  all validation, architecture images and download publication jobs successful.
  PR79 homepage and PR73 raw-log work were accepted, merged and released; their
  clean retired worktrees were moved to ARecyclerBin and merged branches removed.
- PR80 R23/R24 head `ce6ce1dac08ded342122429b64196487ff948b6a`: route visibility,
  ABA fence and two-batch eligibility hydration are committed. CI48326009683
  backend/frontend/browser passed; database job148381475670 is still running.
  Performance48326009613 passed; p3 is independently reading exact measured
  rows/SQL/bytes/timing. No 100000x speed claim. p4 owns uncommitted frontend
  behavior tests; two earlier production files remain frozen and must not be
  staged until committed tests yield named hosted behavioral red.
- PR81 R26 head `72b928e3578119f1f2bb9fb4578e3253086469d8`, CI48331421126 running.
  Empty models persist through atomic publication; omitted/null preserve stored
  models. Prior134138fd6 failed only hosted test formatting; root applied exact
  source-bound Go/frontend diffs without running local formatters.
- PR82 R25 head `f2875549bbcdf3a624ee9998bd119ce80c0a9173`, CI48331595291 running.
  Seven production paths preserve selected stable allocation Name/Remark and
  admin-only log projection. Actual unit failures were matchMedia spy recursion,
  an unsupported RTL query option and popup-role selectors; native review fixed
  only the existing unit test. Independently reviewed E2E now authors17 success
  screenshots across desktop/320/375 card/compact, full values/copy/privacy and
  bounds. Authored screenshots are not observed acceptance; collect this head's
  browser artifact. Reports log-key-label-frontend-red-fix.md and
  log-key-label-e2e-independent.md include exact release hashes.
- PR83 R27 head `1e2543ea4bcc2fae06b20bb638661f3d409aedfa`, CI48330206284 running.
  Same effective model sets collapse into one bucket; all-equivalent multiple
  groups show All, mixed buckets retain member names, single groups retain names.
  Original CSV group order/model order and narrow-screen bounds are preserved.
  Root applied the one-line hosted Tailwind ordering correction after3ba914337.
- PR76 head `118e9ca429c128f48e709bc5c57cb63f90287fe4`, CI48328850046: backend and
  frontend passed; browser and database pending. The actual route reader dropped
  Key Name despite successful metadata writes; it now selects Name and applies
  original Name then Remark. Preserve this console-reader change when merging
  PR80's independent changes to model/model_key_route.go.
- PR67 head `6a156f7863e96fc3f80d02e9fd459c614d8c587b`, CI48329100924: backend
  passed; frontend lint found one unbraced conditional in the existing multi-Key
  test. Native final_acceptance owns that exact correction. Database running;
  browser skipped. Do not mistake earlier formatter repair for final acceptance.
- PR70 head `5b8100a986de7a52df3151111237dc340f3e3a95`, CI48327014118: backend,
  frontend and browser passed; database148384791885 running. Native
  visibility_auxiliary checks actual source-bound report/screenshots and zero
  retries after removal of two unnecessary cleanup navigations.
- PR78 previous85950ebbd passed all four jobs in48318875803,31 browser cases
  without retries and35 migration stages. New `cbdfb01d57aeac9f2f82fbef8a5a8dba0f406611`
  adds real download assertions and pre-generation1440/375 drawer screenshots;
  CI48330686054 must validate this exact head before merge.

### Active Pi ownership

- p2 session01a25b29, sol/max, prior single-request gate passed: tests only in new
  `new-api-channel-test-prompt-20261209`, base6a156f786/branch
  fix/channel-test-prompt-20261209. Owns existing controller request test,
  endpoints/Key-selection UI tests and imported historical prompt browser spec.
  Preserve PR67 admission, main saved-Key scope and all old20261208 WIP. Report
  channel-test-prompt-recovery.md defines G1–G5 and exact narrow scope.
- p3 session01a25b14, sol/max, gate passed: read-only ce6 performance acceptance,
  then model-JSON integration preparation. At73 turns last report; checkpoint80
  and reset after100/actual transport failure. No PR76/80 source ownership.
- p4 session01a25b3e, sol/max: finish R23/R24 frontend tests after new-session
  gate; release channel-visibility-frontend-tests.md before root tests-only
  commit. Earlier API/hook production stays unstaged. Preserve other owners.
- p5 old01a25b0c reached100; root copied the entire session with matching SHA
  A9385A8A424448A0440D70E1C5830E0791BCAF3064F4B9CD1D506AE26F1DF585 and reset.
  New01a25b59 is explicitly restored to newapi/gpt-6.1-sol/max and fully
  redispatched via dispatch-p5-subscription-recovery-01a25b59.txt. New clean
  `new-api-subscription-admin-20261209` starts85950ebbd. Only existing model reset,
  active-users and user-subscriptions tests plus historical subscription-admin
  E2E are writable. Old23WIP, all production and locales remain preserved.
  Baseline model list has four arguments and no cancelUserSubscriptions helper;
  author observable API/UI red without missing-symbol compilation failures.

Original model JSON, subscription administration, channel test prompt, fingerprint,
Key groups/cost and deferred queues remain required. Keep unrelated untracked
`.trellis/tasks/12-08-long-context-cpu/research/` intact. Recycle only after actual
merge and successful publication; final global branch/PR cleanup remains pending.

## Live delivery checkpoint — observed 2026-12-09 16:10 UTC

- PR80 frontend baseline94ef produced actual behavioral failures in closed-page
  loading, selected hydration, hide cancellation, log metadata-only requests and
  fingerprint/selector behavior. Native fixed two test fixtures in9e293b61c and
  applied source-bound hosted formatting in dabe5460d. Production is p4-owned
  after its new-session600k source gate; only the frozen plan's feature/API/hook
  and compatible selector composition is authorized. Report
  pr80-94ef-frontend-red-review.md identifies real assertions separately from
  missing exports and fixture errors.
- PR67 dcfba0e3f reserves the SQLite writer before policy snapshot reads. Native
  independent review accepted exact sourceCB8740A0; CI48340984018 is pending.
  A separate MySQL-selected inference test panics from uninitialized i18n. Its
  existing-file fixture initialization is released and awaiting root commit;
  it is not solved by the SQLite production fix.
- PR78 cbdfb01d5 now passed all four jobs in48330686054. Actual checkout09fbcfea
  has31 browser cases with zero retries/failures/skips, accepted1440/375 screenshots
  and real two-code download assertions. SQLite3.50.4/MySQL8.4.13/PostgreSQL16.16
  redemption and management tests passed. Official migration output binds35
  completed stages to current09fbcfea and released34eee3955; old released9117
  evidence was not reused. Merge and publication are the next root steps.
- PR84 subscription-admin tests were committed bf9fae06e after independent review.
  Its dedicated subscription step completed with27 named behavioral failures
  before the run was cancelled by a later push; build/typecheck passed. Head
  d887b1015 retains needs:frontend but permits independently built browser checks
  after frontend assertions fail. CI48343325169 is running. P5 is authorized for
  the feature-local frontend grant/cancel/identity/error fixes; server plan filter
  still awaits actual browser count failure. Native owns test curly/hosted format
  fixes. Production/old23WIP ownership is not shared.
- Current other heads: PR70 f431aef23, PR76 8192c8ec5, PR81 29bffd0e7,
  PR82 4e5edd56f, PR83 a32effb56. PR70 browser passed; final two preview PNGs
  still need inspection. PR82 browser failed at hiddenTooltip count before all17
  images, under native diagnosis. PR83 new grouping case passed but unrelated
  referral/smoke failures still prevent acceptance. Each final database result
  and all required job results remain separately tracked.

Pi sessions remain p2=01a25b29, p3=01a25b60, p4=01a25b70, p5=01a25b59, all
newapi/gpt-6.1-sol/max. P3/P4 were fully preserved and reset after socket/101turns
respectively. P2 is retrying temporary upstream-unavailable responses; this is
not a429 and does not justify a flash switch. P5 sourcegate608337 and four test
hashes were verified; no repeat context loading is needed. Full prompts, session
backups, source releases and CI evidence remain in the existing Temp handoff
directory. Keep supervision active through implementation and delivery.
