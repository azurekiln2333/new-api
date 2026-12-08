# Verified takeover evidence — 2026-12-08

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
