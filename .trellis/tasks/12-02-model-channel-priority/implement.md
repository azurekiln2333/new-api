# Implement: per-model channel routing priority

## 0. Order relative to other work

Codex does these first, in this order. They are not part of this task's diff.

1. **Wrap up D:.** Commit, push and open a PR to the fork main for the remaining dirty work on `D:\My2KProjects\new-api`. Wait for CI green, then merge. Check every D: worktree branch: either it is merged into main, or it is reported with its reason.
2. **E: equals main.** `E:\MyNewProjects\My2KProjects\new-api` pulls main and equals the fork main SHA. It must not contain build output, `node_modules`, `dist`, caches or temp files.
3. **D: inventory and authorized cleanup.** List every `D:\My2KProjects\new-api*` directory, every worktree, and `D:\My2KProjects\新-api`. Move merged clean linked worktrees to `E:\MyNewProjects\Temp\ARecyclerBin\<basename>` with `git worktree move`; if cross-volume movement fails, use the user's approved `robocopy /E /MOVE` followed by `git worktree repair`. Preserve dirty trees, the main D: checkout, and non-worktree directories. Delete only merged local/fork branches, or obsolete branches after their original SHA is preserved by an `archive/<branch>` tag verified on the fork. Never modify upstream refs, force removal, or manually delete Git worktree metadata. Record paths, branch and capture/merge SHA, archive tags, and outcomes. No file deletion or backups.
4. **AGENTS.md rule + UI wording audit.** See section 5. Ship it as its own small PR.

Only after steps 1–2 does this task start, on one branch in E:: `feat/model-channel-priority-20261202`. No worktrees, copies or backups. Pis work only in E: and never write to D:.

## 1. Rules for every worker

- Read `AGENTS.md`, `web/AGENTS.md` (frontend owners), this task's `prd.md`, `design.md` and this file before editing.
- No local build, test, lint, format, typecheck or DB probe. All checks run on GitHub Actions.
- Edit only the files you own. To change a peer's file, send a message to codex.
- Report results as plain conclusions: what changed, file:line, and whether it is done. No hedging.
- No AI attribution in commits. Only codex commits.

## 2. Ownership split (8 Pis)

| Pi | Owns | Deliverable |
| --- | --- | --- |
| A | new `model/model_channel_priority.go`, `model/main.go` (AutoMigrate entry only) | table, index load/publish helper, effective-priority helper, order/reorder/reset, delete-prune helper. Publish exported signatures early for B, C and D. |
| B | `model/channel_cache.go`, `model/channel_constraint.go`, `model/ability.go` (`GetChannel` only), `model/channel.go` (four delete paths only) | routing uses the effective priority; index loaded in `InitChannelCache`; prune on delete |
| C | new `controller/model_channel_priority.go`, `router/channel-router.go`, existing `router/channel_router_test.go` (four permission rows only); `.github/scripts/released_migration_probe.go` (new table coverage only, reassigned from D after the API freeze) | 4 endpoints, permissions, console error mapping; released-compatible new-table migration and preservation probe |
| D | `model/channel_priority_test.go`, `model/task_cas_test.go` (shared schema/cleanup entry only), `.github/workflows/ci.yml` (selector line only) | routing tests, DB matrix test, shared fixture coherence, CI selector |
| E | `web/src/features/models/` API + types files for priority, including the `types.ts` category union | typed API client, query keys |
| F | `web/src/features/models/section-registry.tsx`, `web/src/features/models/index.tsx` + new priority section component(s); compatible shared presentation/gesture extraction if needed, excluding the guide file | the tab UI |
| G | 7 frontend locales through the existing translation script and hosted generation, `web/src/features/channels/components/channel-priority-guide.tsx`, new `web/src/features/models/__tests__/model-priority.test.tsx` | 7 locales, FE test |
| H | read-only reviewer | the review checklist in section 4 |

Dependencies: B, C and D wait for A's frozen signatures. F waits for E. G waits for the string list from C, E and F. H reviews each slice as it freezes, then the whole diff.

## 3. Steps

- [ ] A: table + helpers, signatures frozen and posted.
- [ ] B: routing integration (memory + DB + untried) and delete pruning.
- [ ] C: controller + routes + backend i18n.
- [ ] D: tests + CI selector.
- [ ] E/F/G: frontend tab, locales and FE test.
- [ ] H: review passes and findings are fixed.
- [ ] Codex: one commit series on `feat/model-channel-priority-20261202`, push, PR to the fork main.
- [ ] GitHub Actions green on the final SHA: Go tests, the three-DB matrix including `TestModelChannelPriorityDatabaseMatrix`, the released-migration probe, and the frontend checks/tests. Record run URLs in this file.
- [ ] Merge. Update the spec (`.trellis/spec/backend/database-guidelines.md` or a new `model-priority` section) with the resolution rule and the `""` zero-value pitfall.

## 4. Review checklist (H)

- With no override rows, routing is byte-for-byte the same as before (memory, DB, untried, retry tiers, weights).
- If the override table/read is unavailable, channel-cache reload still publishes channels while retaining the old index (empty on first load); DB readers log the failure and use channel priority. Cover the missing-table case in D's hosted tests.
- `channelSyncLock` is held whenever the index is read. The reload generation check also covers the index. No new lock-order inversion with `updatePricingLock` (pricing invalidation must stay outside `channelSyncLock`).
- No query uses a struct condition with `group_name = ""`. `commonGroupCol` is used for abilities. `lockForUpdate` is skipped on preview.
- Revision covers channel priority + both override levels. Restore handles nil.
- All four delete paths prune. Id reuse cannot inherit rows.
- Disabled/status deletion locks the selected IDs inside the transaction and uses that same ID set for both override and channel deletion.
- `group2model2channels` slice order: confirm no consumer relies on it.
- Confirm that pricing and task-alias invalidation are not needed for model priority (compare with `publishChannelPriorityOrder`).
- No secrets in API responses. Permissions: ChannelRead for GET, ChannelWrite for POST.
- Frontend reuses the shared components, adds no new route file, and has all 7 locales.

## 5. AGENTS.md rule + UI wording audit (separate small PR, before this task)

- Add a rule under "Project Governance" in `AGENTS.md`: agents give direct conclusions. A user question gets yes/no first, then the evidence (file:line, command output, CI link). No hedging or defensive phrasing ("可能", "暂时无法确认", "不能直接…但可以…", stacked caveats). Unknowns are stated once, as a concrete next check.
- Audit UI strings in all 7 locales for defensive or hedging wording and replace it with plain statements. Example: "Totals are partial and may not include all usage." / "当前总计为部分数据，可能未包含全部用量。" becomes a plain statement of what the number covers, e.g. "统计从 {date} 开始" or "Totals start from {date}". Only change wording and keys; do not change any logic, coverage calculation or data. Update the tests that assert the old strings.

## 6. Rollback

Revert the PR. The table stays, unused and harmless. No data migration to undo.

## 7. User clarification: routing view and priority are one deliverable

Confirmed on 2026-12-02: group selector -> model rows -> expanded channel cards (name, ID, current concurrency / limit). No applicable override means ordinary channel-priority tiers; an override means the effective model-priority tiers. Equal priorities remain weighted peers. This is included in PR #22, which must remain open until this view and hosted gates pass.

- [ ] UI continuation owner: existing `components/model-priority-section.tsx`, `components/model-priority-list.tsx`, `hooks/use-model-priority-order.ts` only if needed, and existing `__tests__/model-priority.test.tsx` under `web/src/features/models/`. Reuse the existing concurrency hook/components read-only. New strings are handed to the translation owner; do not overlap the active response task's shared channel API/types or generator.
- [ ] Root: retain original backend semantics and provide hosted formatting/locale artifacts. Known hosted compile/fixture fixes are separate from user-visible completion.
- [ ] Independent review: verify group/catalog identity, actual priority tiers, finite batch polling, unknown/unlimited semantics and preserved editable scope/reset contract.
- [ ] Root: push the updated priority branch, inspect all PR checks, and merge only after the latest user-facing scope passes.
