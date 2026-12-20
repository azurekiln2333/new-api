# Team 4 pool-antiban implementation plan

## Ordered checklist

1. Baseline and relay prerequisite
   - Confirm task worktree remains based on `8c72298c` and inspect exact `git status`/full current diff before edits.
   - Read relevant complete relay entry/dispatch, account and channel models, logs, current tests, channel dialog/action/provider, drawer and error monitor sources.
   - Locate every real account-pool caller; verify currently observed lack of a production caller. Build a fail-closed relay integration design before claiming account attribution.
2. Quota pause/resume and selection
   - Define typed quota protection policy in existing account metadata with strict validation and secret-free projection.
   - Implement deterministic pure evaluation for bucket ID, kind, unit, freshness/state, reset time, pause threshold, optional resume threshold.
   - Integrate pause and resume into quota refresh with stale-result and concurrent manual-disable/schedulable/delete guards. Reset never revives manual disable.
   - Apply evaluation in the real pool candidate/dispatch selection; include 5h/7d selection and preserve cooldown/capacity/order. Add regression tests first.
3. Channel binding API
   - Add additive account-pool bindings to the existing channel settings DTO and frontend types.
   - Add root-only server update operation that validates account IDs, platform compatibility, optional priority/weight/enabled, legacy IDs and list bounds; atomically updates only the pool settings and reports conflicts/errors without logging secrets.
   - Test channel isolation, compatibility, explicit zero/false and permission denial.
4. Shared frontend dialog and two entries
   - Read and reuse `StaticDataTable`, `Dialog`, current channel action context, channel drawer form and `MultiKeyManageDialog` layout patterns.
   - Implement one Account Pool dialog and one provider-owned open state/current channel identity. Add the row menu action and drawer summary/button to the same open target/component.
   - Implement search, binding, priority/weight override, enabled toggle, quota state display and explicit save/cancel draft semantics. Keep all user text in all seven locales.
   - Add focused Vitest regressions before UI wiring; add real authenticated Playwright coverage for desktop/mobile and persistence/cancel.
5. Actual relay attribution
   - Implement/select actual account only in the shared pool request dispatcher, with no ordinary channel-key fallback for empty pool. Use bounded TTL lease/capacity and defer release on all return/cancel/retry paths if the existing coordination API can be reused.
   - Carry selected identity separate from credentials. Ensure retry switches identity and that consume/error log paths see the attempted account identity.
   - Add controlled upstream actual relay test proving A cooldown leads to bound B, empty/unbound pool dispatches zero upstream requests, and ordinary non-pool relay/billing remains unchanged.
   - If baseline has no prerequisite and scope cannot safely be implemented end-to-end in this task, stop short of false evidence and report exact blocker; do not mark completion.
6. Logs and Error Monitor
   - Store selected account ID/name only under `other.admin_info`; make list/export/self/token projections omit it.
   - Add actual-attempt attribution to Error Monitor's retained sample/filter model only if captured at the same attempt boundary; no lookups against mutable current channel bindings.
   - Render account beside channel in admin desktop/mobile/details surfaces and filter. Add tests that non-admins and exports cannot observe any account fields.
7. Verify and hand off
   - Run targeted `verify.ps1 go <worktree> <targets>` and `verify.ps1 web <worktree> <targets>` serially, including Vitest and Playwright selectors.
   - Check all seven locale JSON files, formatting, test artifacts cleanup and `git status`.
   - Record exact validation commands/results separately from hosted three-database/Redis/live integration gates in `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/handoff-20261217-pool-antiban.md`.
   - Do not commit, push, or edit the main checkout. `STATUS: DONE` only if every assigned acceptance item including actual relay test passes; otherwise record `STATUS: BLOCKED: <specific prerequisite>`.

## Rollback points

- No schema migrations or account credential format changes are planned. Revert only the additive quota evaluator, account-pool settings endpoint/UI, actual dispatcher changes, and attribution presentation if targeted checks identify regressions. Preserve existing account usage, channel settings and unrelated log projection behavior.
