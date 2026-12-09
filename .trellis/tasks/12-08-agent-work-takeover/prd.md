# Take over Kiro and Claude Code work

## Goal

Recover and coordinate the existing new-api PRs and Pi queues handed over from Kiro and Claude Code without expanding feature scope.

## Requirements

- R1. Recover the current Kiro/Claude Code handoff, existing pull requests, Pi assignments, worktrees and Trellis records into one durable coordination record. The user approved creating this task on 2026-12-08.
- R2. Close only the old Claude Code pane `wAC:p7` and Kiro pane `wAC:p8` after reading and preserving their final state, as explicitly requested. Keep Codex `wAC:p9` and the four existing Pi panes.
- R3. Complete the already requested changes represented by PRs #53, #56, #61, #62 and #63, including their outstanding regression, browser, independent-review and CI gates. A source note marked DONE does not establish delivery.
- R4. Preserve and continue the four existing feature queues in their assigned worktrees. Recover their exact requirements from the source documents listed in `research/handoff.md`; do not reinterpret the backlog as permission for unrelated cleanup or feature removal.
- R5. Prioritize the failing Key-model-scope PR #63, the #56 invitation-checkbox defect, and the shared browser-test prerequisites. Integrate ready PRs only after their remaining acceptance gates pass. Preserve both sides of any merge conflict.
- R6. Preserve the new model-mapping requests (prefix mapping, A-Z sorting, retained mappings) and the channel Hide/Unhide request with the five requested status filters. The inherited design treats hiding as management-list visibility only; traffic, enabled state and billing stay unchanged.
- R7. Commit each completed change separately, push to the fork, review the final PR head and verify all required CI jobs before merge. Record release results separately from live deployment observations. Preserve unfinished work and recycle worktrees only after verified integration.

## User additions — 2026-12-08 supervisor continuation

- R8. In the per-Key model manager, provide an action to append the channel's configured models to the current Key model draft, retaining existing draft entries and removing duplicates. Saving persists the resulting explicit Key allowlist; canceling makes no mutation.
- R9. In the same dialog, provide the channel editor's equivalent Add missing models action against the Key's effective mapping. In inherited mode, channel mapping `gpt-6-astra -> gpt-6.2-astra` adds the missing request ID `gpt-6-astra`; it does not add the target as a substitute. Respect explicit overlay/replace mapping modes and preserve unrelated models. No defaults or other controls change.
- R10. Finish the previously authorized independent Key concurrency contract as a priority: inherited Keys use shared channel N, positive explicit limits use separate Key pools, explicit zero is unlimited. Existing Key live counters alone do not satisfy this requirement.
- The user asked where Key names can be customized. Released main has no name field/UI; the separate existing name/groups queue remains unfinished and must be completed under its original scope.

## User corrections — 2026-12-09

- R11. Revise the default public homepage to match the supplied live-glaze hero reference: a full hero glaze canvas, the kiln-temperature readout/gauge/state, and pointer warmth/click-fire interaction. The existing decorative ceramic disc does not satisfy this request. Source reference remains read-only at `D:/azurekiln-company/index.html` and `kiln/css/` / `kiln/js/`.
- R12. Change the homepage pricing CTA label to View models; display site age in calendar months plus remaining days/time; remove the body AzureKilnAPI brand repetition, downward-exploration link, From a spark to your next creation copy and body Docs link. Blend the existing footer into the same glaze/background. Keep protected New API / QuantumNous attribution, navigation, auth and configured custom homepage modes.
- R13. Prioritize completing the overview API instance cards, Key names and the combined Model routing/Model priority interface. The published #53 routing fixes are distinct from combining those two interfaces. Source handoff is not deployment.

Detailed homepage correction and acceptance are recorded in `research/homepage-glaze-revision.md`. Execution is explicitly requested; no additional approval is pending.

## Multi-Key manager additions — 2026-12-09

- R14. In the existing multi-Key manager dialog's Add action, allow optional Key name and remark while adding, avoiding a second edit. The user explicitly permits an additional Batch add action in that manager and selected individually editable names/remarks for each Key. Preserve existing append formats and capabilities; do not change the channel-creation page.
- R15. After a successful append, preserve the currently viewed page, including page2 when that page was already full. Preserve current status filter and page size; never force page1 as a side effect of adding. Failed/cancelled addition does not change page or saved data. Handle a genuinely invalid page after deletion/filter changes consistently.
- R16. Use context-specific Previous page / Next page translations for the manager's paging controls, not generic Previous / Next step wording.
- R17. Add a per-page Key count selector immediately to the left of Previous page, reusing existing pagination/select conventions and supported server limits. Preserve the existing default until the user chooses another size.
- R18. Persist the selected Key status filter across openings and channels for this manager. Selecting Enabled must apply to subsequent manager openings, including their first request; validate stale/invalid persisted values. This is a browser-wide manager preference, not a mutation of channel or Key status.

These are explicitly requested additions to the active takeover. They use a separate
worktree based on reviewed PR66 so the completed Key Name controls are preserved.
Coordinate the later merge with PR67's single-Key concurrency controls in the same
dialog; do not replace either complete file. Hosted regression and real browser
acceptance must cover full pages, filtering, page sizes, reopen/channel switching,
validation/failure/cancel and atomic addition metadata semantics.

- R19. In the same manager's Set models editor, Fetch from upstream or Fetch from channel populates the candidate model list. Add all adds exactly that current candidate list to the explicit Key model draft; it must not silently add every channel model. Fetching itself does not select/save models, and saving is still explicit. Preserve existing selected draft entries, deduplicate exact IDs, preserve mapping-source assistance, and prevent failed/empty/stale/cancelled fetches from exposing unrelated candidates. This user correction supersedes the earlier R8 direct-add behavior for the channel-model action.

- R20. Remove the default homepage's bottom interaction hint, including “Move to warm the glaze · click to stoke the kiln” and its non-pointer fallback in the same paragraph. Preserve the site-age display, temperature readout, glaze animation, pointer/click behavior and all other homepage content. This is a narrowly scoped correction requested on 2026-12-09.

- R21. Remove the hero kicker containing The Azure Kiln and its orange indicator above the main heading. Remove the visible KILN TEMP label while retaining the temperature value, gauge, state and accessible labels.
- R22. Make the public header site title and the Model Square, Rankings and About links bold in desktop and mobile navigation. Scope the three links by their existing route identities; preserve dynamic visibility, destinations and every other control.

## Channel visibility, loading and log metadata additions — 2026-12-09

- R23. Exclude hidden channels from the channel/model routing page and channel dropdowns, including general usage logs and Playground. Models supplied only by hidden channels are absent from the routing page; a model also supplied by a visible channel remains with that visible source. This extends R6's display scope while preserving automatic relay eligibility, status and billing. Channel management retains its explicit Hidden filter and Unhide operation.
- R24. Optimize channel dropdown and Playground loading with many channels. Preserve search, pagination, selected-channel identity, current authorization, model/Key eligibility, cancellation and failure/retry behavior. Measure before/after latency, query/request counts and payload size on the same deterministic dataset in Actions; report the measured factor against the user's requested 100000x target rather than claiming an unmeasured speedup.
- R25. General usage-log cards display a selected Key's nonempty Name first, otherwise its nonempty Remark, otherwise the existing numeric Key indicator. Match stable allocation identity and preserve administrator-only metadata boundaries. Long Chinese, Latin and unbroken names/remarks must remain inside desktop/mobile card boundaries; preserve the layout and access to the full value.
- R26. Make channel model configuration optional on both create and edit. Empty models must save; explicitly clearing a saved list must persist, while an omitted models field keeps the saved list. Preserve the existing empty-catalog behavior (no automatic model route), never interpret empty as a wildcard, and retain mapping/Key configuration and all unrelated validation.

Acceptance for R23–R26 requires focused backend/frontend regressions and real browser evidence, including hidden/visible shared models, selected hidden IDs, hide/unhide refresh, empty create/clear/omitted update, name/remark/index precedence and narrow cards with maximum-length metadata. Database-affecting paths require the real SQLite/MySQL/PostgreSQL matrix. Existing takeover deliveries remain active in parallel.

## Original background

The main checkout was clean at `0029006ec`, 51 commits behind the fetched remote. It has been fast-forwarded to released source `3daac17130ddb2e1d271b14395dcd5181324064f`. Release run `47905580324` succeeded for that source. Twenty-five older Trellis tasks exist, but no task was active before this takeover; their statuses alone do not determine what remains unfinished.

The current operational requirements are in `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/`. Kiro's final response identifies the same queue and worktree ownership found in those files. The former supervisors are stopped and their panes are closed. No new-api watcher process was found during takeover. The four Pi panes remain available; their terminal state is not evidence of successful completion.

## Acceptance Criteria

- [x] R1: The handoff record identifies all five open PRs, their exact heads and observed checks, queue sources, Pi owners and known blockers.
- [x] R2: The final handoff is preserved; a fresh pane inventory contains `wAC:p9` and `wAC:p2` through `wAC:p5`, with neither `wAC:p7` nor `wAC:p8`.
- [ ] R3/R5: Each current PR has a verified final-head review and passing required CI, including applicable three-database and browser checks; no pending or failed check is reported as complete.
- [ ] R4/R6: Each retained queue item is linked to its original requirement, owned implementation, regression/browser evidence and final PR, or verified as already delivered with a source commit.
- [ ] R7: Integrated branches are removed after preservation checks, associated worktrees are moved into `E:/MyNewProjects/Temp/ARecyclerBin/`, and main's latest release result is recorded.

## Scope exclusions and deferred work

- The four large historical goals (100x speed, half the code, regression properties for historical bugs, proof/counterexamples for implicit invariants) retain their original deferred position after the smaller deliveries. This takeover does not claim they are completed or silently reduce their targets.
- No production database cleanup, proxy/provider change or new product behavior is part of the takeover. On 2026-12-08 the user additionally authorized fixing Pi's failure to retry the Chinese temporary-upstream-unavailable error; this narrow agent-tooling correction is in scope.
- Historical completed features are checked against main before reopening; all existing uncommitted work remains with its owner until an explicit handoff.
- The user approved execution with “光速下去做”; the coordination task is in progress. No further execution approval is pending.

## R27 — group equivalent model lists in channel details

The user requested that the channel details drawer show a model list once for all groups with the same effective models. When every configured group has the same model set, show one row labelled All. If one group differs, show two rows; in mixed cases each row retains the names of its constituent groups. Preserve current model order, first-seen group order, empty effective sets and existing single-group display. No backend, permission, configuration or routing behavior changes. Long model and group labels must remain within drawer margins at 320px and 375px. Existing drawer functions remain available.
