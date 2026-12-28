# Take over Kiro and Claude Code work

## Rate-limit recovery — updated 2026-12-16

- Keep the Pi retry limit at 20. Preserve the worktree and assignment on interruption. On repeated failures, use the recovery procedure in design.md with `newapi/deepseek-v4.1-flash-1214` and `max`. Use PowerShell or `MSYS_NO_PATHCONV=1` for slash commands in Git Bash. Check session activity after dispatch.
- pT's next three consecutive tasks are frozen in `E:/MyNewProjects/Temp/new-api-reset-20261212/pT-rate-recovery-20261213.md`: complete the existing Gemini adapter and five regressions without overwriting native model/controller bridge files; freeze exact source/test evidence; then complete the approved Antigravity provider contract. pY owns pane recovery/model selection; pJ owns local wrapper scheduling.

## Unified credential priority — user, 2026-12-13

- PR144 is the immediate delivery priority: one local/CPA credential table, multiple CPA nodes, domain-only CPA address input, and no step-up for routine account/CPA writes. Keep step-up for plaintext export and account deletion. Claude now owns the unified source work previously held by agy; pR owns CI, merge and release.
- Read any failed PR144 job immediately and assign its concrete failure to a Pi. After every applicable check succeeds, run exactly one fresh-session review limited to bugs, resolve its findings, merge and follow release. This is the user-requested review for PR144, not another review gate for older account PRs.
- After PR144 merges, integrate its unified source contract into PR134 CPA-to-local import, PR137 OAuth, and the multi-2API interface while retaining each existing feature.
- PR134 CPA import patch decision - 2026-12-13: pW's three wrapper rounds are source-bound to `9c518f765`, while PR144 is at `85d1461a2`; the implementation diff fails `git apply --check` on the current head, and five newer `cpa-source.test.tsx` cases were not covered. Therefore the patch must be rebased/adapted to `85d1461a2` and the added cases revalidated before it can be integrated; the prior green result is not evidence for the current head. Keep original diffs and trees unchanged.

## Release preservation and audit continuation — user, 2026-12-13

- Never manually cancel a running docker-fork.yml release that has no failed step, including run 49008795204. Preserve cancel-in-progress: false; later main merges queue naturally. Read release state and logs without cancellation.
- After PR133 merged, PR109 passed the final head check and merged as 9a9efbca2f6e6b6f1c3ac181f9eab74f9389af2c; follow queued release 49009584931 to its actual result. Preserve its eight unfinished C2 files for separate delivery.
- Continue R54 through PR136: Root/browser, target-bound fresh proof, transaction-authoritative actor checks, old credential revocation and durable audit; full three-engine security verification remains required.
- PR114 ownership includes the existing export-logs-dialog.tsx and common-log-mobile-card.tsx open/close pause bindings, retaining all export, field inspection and other UI behavior.

## Sprint priority and continuation — user, 2026-12-12 18:19 +08:00

- Prioritize local verification, push, green CI, merge and release of account HTTP #130 and credentials UI #119. Keep original account-store/UI WIP intact and integrate in isolated recovery worktrees. Source credential import/export proofs use non-nil empty IDs under the frozen v3 contract; export query IDs are validated separately.
- Allocate Actions slots first to performance #118/#113, account #130/#119, and near-green #99/#107/#109/#129/#122. Lower-priority PRs become green locally before pushing; avoid frequent pushes. Merge green PRs in a coordinated window to reduce duplicate Docker packaging. p2 separately received explicit authorization for #128.
- All local Go/frontend checks use the current E:/MyNewProjects/Temp/local-ci-tools/verify.ps1 wrapper only, with shared mutex, 2.5GB free-memory guard, bounded focused tests and immediate artifact/junction cleanup. v2.1 announced hash: 60E8963F0D755DF56BD6987846C9A4778F2DC5F010C50DC83D790A5E17A26DA2. Do not bypass it or install dependencies per worktree.
- Once a Pi finishes #130/#119, immediately continue approved Phase 0 CPA import and Phase 1 unified OAuth engine in 12-12-sub2api-pool-platforms-and-antiban, plus CNB organizations and POST /api/account/cnb/register in 12-12-multi-2api-credentials-and-cnb-org. Preserve scoped ownership and run the wrapper before delivery; no idle time while waiting for CI.

## Goal

### Immediate shared-CI hotfix — 2026-12-13

Repair the Pyroscope ownership fixture timeout inherited from PR113 through an
isolated minimal PR. Preserve the production zero/default 15-second upload rate
and all actual CPU-upload, ownership, heap/alloc and failed-start assertions; only
the serial child-process fixture injects a shorter rate and restores it. PR132
contains commit `7d31f692d` in `new-api-pyroscope-upload-test-20261212`. The approved
v2.2 wrapper was rejected before vet/test by its 2500 MB memory guard (1354 MB
available). The user authorized hosted verification instead; do not bypass the
guard or stop user applications. Merge only after successful required checks and
follow the Docker release. PR118 final R/W/main integration `a2aab8a3e` was pushed
after focused model/common passed (5.410s/7.087s); final DB/race and five-sample
performance evidence remain required.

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

## R28 — homepage differentiation and seamless footer (user, 2026-12-10)

User: "首页的窑面那个颜色啥的能不能给他改一下或者整个界面近似就好不要1:1照搬我另一个官网 不然太一样了 就是大体差不多 做出点差异化" and "上面和页脚的衔接过渡不自然 / 好像是做了渐变吧 但是过度不自然 / 看起来有点割裂".

- R28a. Keep the concept and the R11/R12/R20–R22 contents (live glaze canvas hero, temperature value/gauge/state, pointer warmth and click interaction, site age, Enter console / View models / Create account, integrated footer, protected attribution, custom homepage modes, reduced motion). Make it clearly distinct from `D:/azurekiln-company` instead of a 1:1 copy: on main the glaze shader colours are the reference's line for line (`web/src/features/home/components/glaze-renderer.ts:46-63` vs `glaze.js:39-56`), the font trio is the same (Instrument Serif / Noto Serif SC / JetBrains Mono), and the English subline and "Glaze stable · STABLE" copy the reference text. Change the glaze palette and pattern, the readout/gauge styling, the Latin display and mono fonts, and the hero copy that is verbatim from the reference (translations through the i18n generator). Overall layout stays similar.
- R28b. The hero flows into the footer with no visible band, edge or colour jump at desktop, tablet and phone widths, in light and dark themes. Likely cause on main: `.kiln-hero-shade` ends in flat `--kiln-paper` at the hero bottom (`web/src/styles/kiln-home.css:110-117`) while the footer sits on `.kiln-shell::before`'s own gradient (`:54-61`), so the colours differ at the seam.
- Acceptance: side-by-side screenshots against the reference show a different palette/texture/fonts; Playwright `e2e/web/tests/homepage.spec.ts` extended with the seam check (sampled background colours just above and below the hero/footer boundary differ by less than a small threshold) and existing homepage assertions kept; screenshots at 1440/768/375 in both themes reviewed by root before merge.
- R28c (user, 2026-12-10: "自开窑以来 06个月 : 14天 : 07时 : 17分 : 29秒 这个东西看看能不能挪到页脚去"). Move the site-age display out of the hero (`.kiln-hero-bottom`, `kiln-home.tsx:113-115`) into the homepage footer, as one quiet line that matches the footer text.
- R28d (user: "这个时间我看着特别奇怪 看看能不能改改"). Replace the zero-padded "06个月 : 14天 : 07时 : 18分 : 11秒" form (`site-age.tsx`: `padStart(2,'0')` on every part, " : " between unit-labelled parts). Keep months + remaining days + time of day (R12) but read naturally, e.g. "自开窑以来 6 个月 14 天 · 07:18:11": no padding on months/days, units as words, the clock part as hh:mm:ss in tabular digits so it does not jitter; unavailable start date keeps its existing message.
- R28e (user: "以算为火…1278°C 这个整体布局下移 就是屏幕铺满 … 这个居底"). The hero fills exactly one screen (100svh, no forced 800px minimum that overflows short screens) and the title, subline and temperature readout sit at the bottom of that screen; with the site age gone from the hero no separator line remains above them.

## R29–R31 — Models routing default, supplier filter, hidden channel filters (user, 2026-12-10)

- R29 (user: "我现在点模型进去…为什么首选的不是模型路由而是模型"). The sidebar Models entry opens Model routing by default. Cause: the sidebar URL is `/models/metadata` (`web/src/hooks/use-sidebar-data.ts:197`) although the registry default is `routing`. Users without routing permission still land on Models (`web/src/features/models/index.tsx` fallback). Built on PR76, which removes the separate Model priority tab ("模型路由页怎么和模型优先级还没合并").
- R30 (user: "模型路由 根据供应商筛选 有没有只显示当前所有模型列表中有的供应商 / 没归属任何供应商怎么没有一个其他可以筛选"). The Model routing Supplier filter lists only suppliers that own at least one model in the routing list, plus an "Other" option for models with no supplier (or an unknown supplier id). Today the options are every vendor from all vendor pages (`model-routing-section.tsx:210-216` in PR76) and unassigned models cannot be selected.
- R31 (user: "渠道隐藏做得有点割裂 我已启用 已禁用 还能筛选出隐藏的渠道 / 只保留已启用已禁用已隐藏 然后全部 … 全部也不显示已隐藏 除了已隐藏之外其他都不显示已隐藏"). Channel management status filter options become exactly All / Enabled / Disabled / Hidden. All, Enabled and Disabled exclude hidden channels; only Hidden lists hidden channels (enabled or disabled). Remove the Not hidden option; an old saved/URL value for it maps to All. Today Enabled/Disabled filter only on status (`model/channel.go:1119-1122`, `controller/channel.go:177-182`). Applies to every channel list/count/search path that takes the status filter. Hiding still does not change forwarding, enabled state or billing.

## R32–R35 — probe opt-out, 429 avoidance, Add key label (user, 2026-12-10)

- R32 (user: "渠道禁止测活开关 如果打开了这个开关外面的渠道卡片就隐藏测试连接的开关…有渠道禁止测活的 / 禁止测活打开后 那个测试渠道健康的开关打开就直接无视该渠道"). Per-channel switch "No health probes" (default off). When on: the global automatic channel test (`AutoTestChannelEnabled`, `controller/system_task_handlers.go:84-88`) and "test all channels" skip the channel; the channel card/row hides its Test connection action. Turning it off restores today's behaviour. Real traffic, enabled state and billing are unchanged. The alternative the user offered ("测试连接改成有意义的对话") is covered by the editable test prompt already in progress (p2, channel test prompt).
- R33 (user: "有渠道429禁止频繁重试的 那能不能有个开关让它就是429之后尝试1次2次直接避开即便该渠道优先级很高"). Per-channel switch "Avoid after 429" with a small attempt count (1 or 2) and a cooldown. After that many upstream 429 responses, routing skips the channel for the cooldown even when its priority is highest, then tries it again. Only upstream 429s count; the gateway's own capacity-saturated 429 (`types.ErrorCodeChannelCapacitySaturated`) does not. Today avoidance is per request only (`setting/operation_setting/channel_affinity_setting.go:37` `RetryAvoidFailedChannels`). Design must state multi-node behaviour, what happens when every candidate is cooling down, and log/visibility of the cooldown.
- R35 (user: "多密钥管理 为什么添加密钥是添加分配条目 这个改一下文本"). The multi-Key manager's add action reads "Add key" / "添加密钥" (today key "Add allocation" → "添加分配条目", `web/src/i18n/locales/zh.json:340`), with matching wording in its dialog title/confirm button and all seven locales through the generator. No behaviour change.
- R35b (user: "多密钥管理 那个密钥表格 分配条目ID改成密钥ID"). The multi-Key manager table column header reads "Key ID" / "密钥ID" instead of "分配条目ID". Review every user-visible "分配条目" wording in the manager (column, tooltips, toasts, empty states) and use "密钥" consistently; locale keys through the generator; no API/field rename.
- R35c (user: "列表列项顺序把名称挪到id和密钥之间状态挪到最后面"). In the multi-Key manager table, column order becomes: Key ID, Name, Key, …(other columns in their current order)…, Status last. Selection checkbox and row actions keep their current positions/pinning; saved column visibility keeps working.
- R35d (user, again: "密钥禁用启用的二次确认弹窗对话框为什么还没删掉 点击按钮直接禁用启用"; first asked 2026-12-07 as queue item Q8 in `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/queue.md:35-37`, never delivered: its worktree was recycled without commits). Single-Key Enable/Disable in the multi-Key manager runs immediately without the confirmation dialog (same request, revision, toast, reload and conflict handling); the button shows pending while the request runs. Delete, enable-all, disable-all and delete-disabled keep their confirmation.
- R35e (user: "密钥的禁用原因为什么没地方设置？？放在备注对话框里面吧"). The Key remark dialog also edits the Key's disable reason (shown where the manager shows it today). Saving uses the existing revision/conflict rules; an empty reason clears it; the reason does not change enabled state. If the server has no write path for the reason, add the smallest one next to the remark update with the same authorization and audit.

## R36 — Key concurrency groups (user, 2026-12-11)

User: "key并发的 比如说我添加了几个key是共用10个并发 添加了6个key 2个共用10并发 3个共用10并发 怎么设置这个组 / 有没有做这个的". Not available today: PR67 (live) gives each Key exactly one of three modes — inherit (shares the channel's single limit N with every other inheriting Key), a positive own limit (a separate pool for that one Key), or 0 (unlimited) (`model/channel_key_entry.go:99`, `MaxConcurrentRequests`). Several Keys cannot share a second pool inside one channel; the only workaround is splitting them into separate channels.

- In one multi-Key channel, the admin defines named concurrency groups, each with a limit, and assigns Keys to a group. Example: 6 Keys → group A (2 Keys, shared limit 10), group B (3 Keys, shared limit 10), 1 Key on the channel limit or its own limit.
- Existing modes keep their exact behaviour and stored values: inherit = channel pool, positive own limit, 0 = unlimited. A Key belongs to at most one pool. Existing channels need no migration of values.
- The multi-Key manager shows each Key's group and live usage per group; group create/edit/delete with confirmation when Keys are still assigned.
- Same enforcement path as PR67 (relay, channel test, fingerprint and every other request path that takes a Key slot), multi-node behaviour as PR67; three-database CI for the new storage.
- Acceptance: unit + DB tests that two Keys in a group of 10 together never exceed 10 concurrent requests while a Key in another group is unaffected; Playwright for creating a group and assigning Keys at desktop and 375px.

## R37–R40 — channel fingerprint page (user, 2026-12-11)

- R37 (user: "指纹检测会向所选渠道发送付费请求。匹配结果只是相对于参考库的排序，不能证明模型身份、质量或真实性。 / 轮询 · 回复不使用流式输出。每个样本运行时会刷新状态和已用时间，请求结束后显示输出。渠道指纹检测这些字都删掉"). Remove the top Alert and the "Polling · Replies are not streamed…" line on the Channel fingerprint page (`web/src/features/service-status/fingerprint.tsx:1040-1053`), and update `__tests__/fingerprint.test.tsx:294`. Unused locale keys are removed through the generator. The page title stays.
- R38 (user: "3个提示词 如果一个失败了 为什么没有重试按钮"; first asked 2026-12-07 as the per-round retry of `feat/fingerprint-retry-result-20261207`, WIP commit `10721c26e`, never delivered). Today Retry sample appears only when the whole job has stopped, the preview is still in memory and the server says `retry_allowed` (`fingerprint.tsx:1268-1275`). Every failed sample shows a Retry button as soon as it fails, also while other samples are still running and after a page reload; when the server refuses a retry, the button stays visible with the reason instead of disappearing. Server-side retry budget and charging rules stay as they are; changing them needs root's review.
- R39 (user: "那个输出结果也不能手动填写是不是"). Confirmed: there is no manual input. Each sample gets a "Paste reply" action: the admin enters the model's reply text for that prompt (obtained elsewhere), the sample is scored with that text without sending a paid request, and it is marked as manually entered in the result. The design states whether the scoring endpoint accepts supplied text today; if not, add the smallest server path that reuses the existing scorer and keeps the existing authorization.
- R40 (user: "结果是不是还没有做明确展示 不是说 https://lm.ikale.io/ 1:1照搬布局除了风格对齐站内嘛"; first asked 2026-12-07: result header with the detected model's logo in bold). The result area copies the layout of https://lm.ikale.io/ one to one (same blocks, order and proportions: the prominent verdict/top match with model logo and name in bold, then the ranked candidates and per-sample details), styled with new-api's components, colours and typography. Existing data, actions and ranking semantics are kept. Acceptance includes side-by-side screenshots against lm.ikale.io at 1440 and 375 reviewed by root before merge.

## R41 — concurrency "Stale" label (user, 2026-12-11)

User: "如果并发显示已过期。。不要显示已过期三个字在旁边。。。有做颜色区分就好了". Remove the visible "Stale" (已过期) text next to the concurrency reading (`web/src/features/channels/components/channel-concurrency-context.tsx:128,185,194`, `drawers/channel-concurrency-summary.tsx:122`). The stale state keeps its existing colour distinction and stays available to screen readers (aria-label/tooltip). "Refresh failed" is unchanged.

## R42 — production incident 2026-12-11 and the permanent concurrency fix (user: "并发的问题能不能彻底根治 从上个月修到现在 一开始是幽灵并发显示 现在是显示0/10实际又说请求阻塞")

Incident: from the 17:16 deploy of e06be50 (#67 Key concurrency pools) channels whose configuration changed (enable/disable, auto-disable, Key edits) stopped receiving requests. The UI showed 0/10 and the channel test hung. Cause: `model/channel_capacity_policy.go:81` UpdateChannelCapacityParticipant only clears `pending_fingerprint` when every `channel_capacity_participants` row is inactive, and rows of dead processes (every container restart leaves one boot_id with active=true) never expire by design. Admission then returns `channel_capacity_saturated` locally (`service/channel_capacity_policy.go:55-62`) without contacting the upstream, and the channel test waits in `WaitAllocation`. Production had 4 boot_ids, 3 of them dead, and channels 89/129/145 were pending. Mitigation applied by root at 22:2x: backup `/root/ccp-backup-20261211.csv`, `/root/ccpol-backup-20261211.csv`, then the 3 dead boot_ids were set `active=false, retired=true`; pending cleared and channel 89 served requests again.

Permanent fix requirements:
- One source of truth for admission and display. Admission and the 0/10 display read the same Redis lease set with per-lease TTL and renewal (already present). The display can never disagree with admission.
- Remove the DB drain gate (`channel_capacity_policies` pending/participants) from the request path. A limit or Key-pool change applies to new admissions immediately; in-flight requests finish under the old lease. No state that waits for another process to report can block admission.
- Liveness by expiry only: anything a process holds (leases, waiters, markers) expires when it stops renewing. A killed process, a restart, a Redis restart and a deploy can never leave a channel blocked for longer than the lease TTL (30 s).
- Kill switch: env `CHANNEL_CAPACITY_ENFORCEMENT=off` disables all concurrency admission (counting only), so production can be unblocked without a DB edit.
- Error transparency: a request refused locally for capacity logs the reason (`saturated` with the live count, or `unavailable` with the Redis error class). The channel test shows that reason immediately instead of waiting.
- Mandatory tests that model the failures seen so far: (1) process killed with leases held → new process admits after TTL; (2) dead boot rows left in DB → no effect on admission; (3) config change while requests are in flight → new admissions use the new limit at once and nothing blocks; (4) display count equals admission count under concurrent load; (5) Redis restart mid-request → no permanent block. They run in CI on SQLite/MySQL/PostgreSQL with Redis.
- Release gate: after each release that touches capacity, routing or relay, root runs a post-deploy probe. One request per enabled channel group, plus a check that the `channel_capacity_saturated` rate with live count below the limit is zero. Root reports it before saying the release is done.
- R36 and R42 ship together (user, 2026-12-11: "key的组 比如2个key3个key为一组并发共享的这个也好好做一下 全部检查清楚绝对不要再犯并发的错误了"). A Key group is one more pool in the same single lease mechanism: pools are channel default, per-Key own limit and named group, each one Redis lease set with TTL. A Key belongs to exactly one pool. Group changes apply at once with no drain gate. All five R42 failure tests also run with groups. One Pi implements, and a separate fresh Pi reviews only the concurrency invariants before merge.

## R43–R44 — Model routing page (user, 2026-12-11)

- R43 (user: "我删除掉的分组 为什么在模型路由页还能被列出来"). Cause: the routing page builds its group list from every model's `groups` (`web/src/features/models/components/model-routing-section.tsx:222-230`). Those come from abilities, so groups deleted from the group settings but still written on channels appear. Production has GroupRatio = default, vip, svip, ultra and ultramax, while abilities also hold claude, deepseek, gpt and kiro. The routing page and its API list only groups that exist in the configured group list. A channel that still names a deleted group is shown as a warning in the channel list ("group no longer exists"), not as a routing group. Saved routes keep working, and no data is deleted automatically.
- R44 (user: "模型路由页能不能在每个模型显示当前的总并发数"). Each model row shows its current total concurrency in the selected group, live/limit. Live is the sum of live leases of the channels/Keys serving that model, and the limit is the sum of their pools (unlimited shows ∞). Both are read from the R42 single lease source, so the number always equals what admission sees, refreshed with the existing concurrency polling. Built after R42.
- Rule confirmed by the user: a model's custom route order always ranks above channel priority. Today `model/model_key_route.go` tries the saved order first, then appends unlisted channels by channel priority (`appendModelKeyRouteRemainder`, lines 228-265). Every change must keep this, locked by a regression test.
- R42 multi-node (user: "多节点并发也一直有问题一直出现并发协调问题 这个问题已经困扰了我太久了"). Every node admits only through the same Redis lease sets, with no per-node local counter, waiter or policy state deciding admission. Lease expiry uses Redis server time only. A node that dies, restarts or loses its network releases its share within one TTL, and no other node waits for it. CI adds a two-gateway-process test sharing one Redis and one database: concurrent load on both never exceeds the limit, the live count on each node's UI equals the shared count, and killing one process frees its leases within one TTL while the other keeps serving. Multi-node runs are part of the R42 acceptance, not optional.
- R42 audit first (user, 2026-12-11: "所有的一切都是并发问题 有没有让codex从头到尾仔细检查并发的所有逻辑问题"). Before the R42 rewrite is merged, a complete end-to-end audit of every concurrency path is a deliverable: `concurrency-audit.md` in the takeover research folder. It lists every place that acquires, renews, releases, waits for, counts or displays capacity, with file:line, who releases it on each exit path (success, upstream error, client abort, timeout, panic, retry to another channel, stream end, websocket close, process kill), and what happens on restart, Redis restart and with two nodes. Paths to cover: relay (chat, responses, claude, gemini, image, audio, embeddings, realtime/websocket, task submit and poll), retries and channel/Key switching, channel affinity, multi-Key selection and Key pools, channel test and test-all, automatic channel test, fingerprint probes, upstream model update check, Codex usage, Playground, request plugins, the console concurrency displays and the capacity metrics endpoint. Every finding gets a failing test before its fix. The reviewer Pi checks the rewrite against this list line by line. The audit also covers the bugs fixed since November (ghost concurrency, queued websocket, SQLite writer, drain gate) and proves each is impossible in the new design.

## R45 — report every "same thing, several sources of truth" outside concurrency (user, 2026-12-11)

User: "为什么总是这一套数据源那一套数据源呢 … 检查其他地方是否也出现这一套数据源那一套数据源不统一的问题 有就报出来我看看 除了并发的问题以外其他同一个东西多套数据源的报出来别直接改".

This is a read-only audit; no code changes. Deliverable: `single-source-audit.md` in the takeover research folder, written for the user in plain Chinese. Each finding gives:
- the item (what the user sees: one value, status or list);
- every place it is stored or computed, with file:line: DB table/column, option key, Redis key, in-memory cache, frontend constant or derived state;
- which one each reader uses (relay, console page, API, background job);
- a concrete way they can disagree, with an example;
- whether it has already caused a visible problem (with evidence) or is latent;
- a one-line suggested single source.

Areas to check at least: channel enabled/disabled state (DB status, abilities.enabled, channel cache, auto-disable/auto-enable, hidden flag); channel and Key priority/weight versus model routes (`model_key_routes`, `model_channel_priorities`, abilities priority); group lists (GroupRatio option, abilities groups, channel group strings, user group, token group, routing page, pricing page; R43 is one instance); model lists (channel models, abilities, Key models/scope, model metadata, pricing, upstream model update); Key status/name/remark (channel key text versus `channel_key_entries`); user quota/used quota (DB, Redis cache, token remain); token status/remaining; channel health/response time/test results versus error monitor and service status; channel affinity records; pricing/ratios (legacy ratio tables versus billing expressions versus displayed prices); options in DB versus in-memory `common.OptionMap` across nodes; usage statistics (logs versus aggregated tables versus dashboard caches); the multi-node cache refresh of all of the above.

Root reports the list to the user. Nothing is changed until the user picks which items to fix.

## R46–R48 (user, 2026-12-11)

- R46 (user: "resume会导致渠道不一样报错那个400 什么encry content"). A resumed Codex session that lands on a different channel fails, because Responses input carries `encrypted_content` (reasoning / function output) that only the original upstream can decrypt. Production logs at 22:20 and 22:22 show "Encrypted function output content could not be decrypted or decoded." and "Upstream encrypted content error". `encrypted_content` has no handling anywhere in the Go code. Required: (a) channel affinity pins a Responses conversation to the channel and Key that produced its encrypted items (affinity key from `prompt_cache_key` / session headers, already recorded in `channel_affinity`), and the pin survives a gateway restart; (b) when that channel is unavailable, or the upstream still returns the encrypted-content error, the gateway retries once on the next channel with `encrypted_content` stripped from reasoning and function-output items instead of failing the request; (c) the usage log notes "encrypted context dropped". Tests use a mocked upstream for both cases.
- R47 (user: "渠道亲和性的标志能不能显示在key名称左侧而不是右侧"). In usage logs and every place that shows a Key name with the channel affinity icon, the icon goes before the name, so long names cannot push it out of alignment. Truncation of long names is unchanged.
- R48 (user: "为什么手机端无法正常渲染首页"). The production homepage (`https://newapi.azurekiln.cn/`, release e06be50) does not render correctly on phones. Reproduce with Playwright on production at 375×740 and 390×844, using WebKit and Chromium mobile emulation and touch. Capture screenshots and console errors, and find the cause (glaze canvas/WebGL, 100svh layout or fonts). Fix it in the R28 PR #94 if the same code is involved, otherwise in its own PR. Acceptance: screenshots at both sizes and engines reviewed by root before merge, plus a Playwright mobile test that fails before the fix.

## R49 — show/hide disabled Keys on the Model routing page (user, 2026-12-12)

User: "模型路由页支持显示隐藏已禁用的密钥 包含手动禁用或渠道禁用". The Model routing page gets a "Show disabled Keys" toggle, off by default. When it is off, Keys that are disabled are hidden from each model's route list, whether disabled manually, auto-disabled, or belonging to a disabled channel. When it is on, they are listed in their saved route position, greyed out, with a reason badge: Key disabled (manual), Key auto-disabled, or Channel disabled. The toggle is remembered per browser like the other routing filters. It only changes the display: the saved route order, routing behaviour and the custom-order-above-channel-priority rule do not change, and dragging/reordering still includes hidden disabled Keys in their saved positions. Tests: unit tests for each disable source, plus Playwright toggling at desktop and 375px. Owner: the team doing R43/R44 (wAC:pJ), same PR family as #100.
- R49 reorder invariant (user: "不能说我在隐藏已禁用key的状态下调整顺序导致顺序错乱"). Reordering while disabled Keys are hidden moves only the visible Keys relative to each other. Every hidden Key keeps its exact saved position relative to its visible neighbours, so the saved full order equals the old full order with only the moved visible Keys changed. Required tests with hidden Keys at the start, the middle and the end of a route: drag the first visible Key to the end, drag one across a hidden Key, and save. Then assert the saved full order and that turning the toggle on shows the hidden Keys exactly where they were. A save that would change a hidden Key's position is a bug.

## R50–R55 — items from the agy session not yet in Trellis, plus new requests (2026-12-12)

- R50 (user: "排行榜 今天 本周 本月 今年 全部都是1天内 1个星期内 1个月内 1年内的 … 要么就全做一下 今天 本周 本月 本年 24小时内 7天内 30天内 365天内"). Rankings periods offer both calendar windows (Today, This week, This month, This year, in the site timezone, with the week starting Monday) and rolling windows (Last 24 hours, Last 7 days, Last 30 days, Last 365 days), plus All time. Each label must match its computation. The backend gets explicit period keys, and the default stays the current behaviour, relabelled as rolling. Owner wAC:pY (UI queue).
- R51 (user: "多密钥渠道不支持余额查询 … 应该归类在多key同组并发那里 因为多个key可能属于同一个账号的 所以获取到的额度 是同一组账号共用的"). Multi-Key channels support balance/quota queries per R36 Key group. A group represents one upstream account: one query per group, and the result is shown as that group's shared balance on every member Key and on the group header. Keys without a group are queried individually. Use the provider's balance/usage endpoint where it exists, including sub2api-style quota endpoints (`sub2api` `openai_quota_service.go`, `claude_usage_service.go`). Owner wAC:pJ with R36.
- R52 (agy session: "日志的话渠道那一块还要多显示打到哪个账号去了方便排查故障"). Usage logs and their detail show the pool account that served an account-pool request (name/id, masked), next to the channel and Key. Owner wAC:pR (account pool child 4).
- R53 (agy session, questions to verify with tests, not to change behaviour): removing a model from a channel must not delete that model's historical token/usage statistics or ranking records; deleting a model from every channel keeps its ranking history; clearing usage logs never changes user balances, quota or billing records. Where a statistic is derived from logs, the R45 A11 finding applies; the clear dialog states which statistics are recomputed from logs. Owner wAC:pY.
- R54 (agy session: "删除账户 … 应该是假删除标记删除实际数据都在可恢复"). Users are soft-deleted today (`model/user.go:143` `DeletedAt`). Verify with tests that self-service account deletion soft-deletes, keeps logs, audit and billing records intact and restorable by root, and that the deleted user's tokens stop working (upstream fix `3a407cc9b` is in `12-12-upstream-security-and-fix-cherrypick`). Owner wAC:p14 (security audit).
- R55 (agy session: "我要做全站公告的 注意事项 … 安全审计收集数据是必然的 / 不要带上各种emoji / 字也不要过多 / 小伙伴能不能换成佬友 / 不予退还 恶意退ldc的用户也直接永久封禁 / 我现在就单一分组 计费都是随意赠送的额度"). Draft the site announcement notice in plain short Chinese with no emoji: request content is recorded and reviewed for security, abuse is banned, quota is free and gifted, non-refundable, malicious LDC refunds mean a permanent ban, and users are addressed as 佬友. Wording elsewhere changes "小伙伴" to "佬友". The user keeps editing their own markdown, so the draft is a suggestion for the user, and the stored notice is not overwritten without the user's approval. Owner wAC:pY with `12-12-misc-console-ux` M2c.

## R56 — shorten CI/CD waiting (user, 2026-12-12: "是不是cicd等待的时间过长了 测试能跳过的就跳过 比如曾经测过的东西就别再全部测一遍了")

- R56a. Scope detection, from agy's patch `E:/MyNewProjects/Temp/new-api-reset-20261212/agy-ci-scope.patch`: PR jobs run only for the changed areas. Frontend-only changes skip backend and DB integration, and docs/Trellis-only changes skip all jobs. Skipped required checks must count as passing in branch protection.
- R56b. No re-test of an identical tree. Before running, every CI job and the release "Validate release commit" step look up a successful run of the same git tree SHA (`git rev-parse HEAD^{tree}`) for the same job. If one exists, the job reports success with a link to that run and exits. A merge commit whose tree equals the PR head's already-green tree therefore skips validation and goes straight to image build.
- R56c. When the trees differ (main moved), the release validation runs only the jobs whose scope changed between the tested tree and the release tree, using the same classifier as R56a.
- R56d. Caches: Go module/build cache, bun install cache, Playwright browsers and Docker layer cache (gha) in every workflow that builds. Superseded runs of the same PR branch are cancelled (`concurrency: cancel-in-progress` for PR events only, never for main/release).
- R56e. The DB integration matrix runs the test packages touched by the change on PRs, and the full matrix on main merges and on a nightly schedule.
- Acceptance: the PR description lists typical wall-clock before/after for a frontend-only PR, a backend PR, and a release of an already-green PR, with run links. No required check is weakened for code that actually changed.

## R57 — frontend-first parallel mode (user, 2026-12-12: "前端要改的要写的能并行的全并行下去快速写完做完 后端再继续慢慢补齐")

Every free Pi takes frontend work first. Where the backend is not merged yet, the UI is built against the API shape written in the backend task's design/PR description, and unit tests use mocked responses. Playwright runs against the real backend once it lands. To avoid merge conflicts, each frontend area has one owning team:

| Area (web/src) | Owner | Items |
|---|---|---|
| features/accounts, proxies, CPA tab, credential import/export UI | wAC:pR | Credential phase 1 UI, all import/export dialogs, quota bars |
| features/usage-logs (details dialog, raw request viewer), security center | wAC:p14 | Security center tabs, shared raw viewer redesign (D3), IP column (D7), suspected badge (D9), usage-log auto-refresh 1/5 min with new-row transition (misc-console-ux) |
| sidebar/navigation, playground, dashboard/overview, wallet, codes pages, rankings, home, service-status/fingerprint | wAC:pY | ui-navigation-and-playground, ui-overview-and-wallet, ui-codes-consistency, R50, R48 mobile home, #98 fingerprint |
| channels, models/routing, keys page, system settings, notices/announcements | wAC:pJ | #111 R49, R36 group UI, R44 UI shell, Key import dialog with CC Switch targets, API address quick hide, settings regrouping (OAuth merge, bot protection, special group rules, console content under Site & brand), unified notice page with read/like |
| components/ui/card.tsx and styles/index.css only | wAC:p1A after perf PRs | MD3 outlined surfaces at the token/primitive level only. Per-feature shadow cleanup is done by each area owner in its own PRs. |

Backend pieces of these items follow after the UI, filled in by the same team.

## R58 — desktop installer build for fork releases (found missing by the history audit, 2026-12-12)

User, 2026-11-25: "我需要确保云端cicd工作流完整，以及各个客户端版本的构建产物和完整安装包构建工作流。。" Audit: `E:/MyNewProjects/Temp/new-api-reset-20261212/missing-requests.md` M01. Today `.github/workflows/electron-build.yml:4-9` skips hyphenated tags, so `custom-*` releases never build the desktop app. `:66-86` passes `custom-*` to npm version unchanged, `:13-16` builds Windows only, `:58-65` does not point the updater at the fork, and `docker-fork.yml` never calls it. Required: every fork release builds the full Electron installers for an explicit platform matrix (at least Windows and Linux; macOS if the runner and signing allow), with a valid version derived from the custom tag and the updater feed pointing at the fork. Installers and checksums are uploaded to the same GitHub release. Scheduled after credential phase 1 and R57, with R56 owner wAC:pJ.
## R59 — homepage non-selectable hero text with pointer pass-through and unified footer copyright block (user, 2026-12-12)

User: "把路由炼成火，让每次请求成器。 / 每次请求都像新坯，循火成形—— 稳住火候，烧至 1278°C。 / 1197°C 首页这些文本 我点击就会选择文本 能不能禁止点击选择？？实现更好的点击效果？？就算点击了文字也透传到后面背景？？© 2026 AzureKilnAPI. 版权所有。© 2026 New API. 版权所有，由项目贡献者设计与开发。两个能不能放在同一块 这样一个在中间一个在左边一个在右边很奇怪啊".

- R59a (Hero text non-selectable & pointer pass-through): In `web/src/styles/kiln-home.css` (and `web/src/features/home/components/kiln-home.tsx` if needed), apply `user-select: none; -webkit-user-select: none` to `.kiln-hero` so clicking or dragging any hero text (title, description, temperature readout/state) never highlights text or displays an I-beam cursor. Set `pointer-events: none` on `.kiln-hero-content` (covering `.kiln-copy` and `.kiln-readout`) and restore `pointer-events: auto` strictly on interactive links/buttons inside `.kiln-actions` (`a, button`), so clicking anywhere on the hero copy or readout passes straight through to `.kiln-hero` and triggers both `GlazeCanvas` heat burst and `KilnEffects` click glow while preserving full click/keyboard/screen-reader accessibility for the action controls.
- R59b (Unified homepage footer copyright block): In `web/src/components/layout/components/footer.tsx` (and `kiln-home.css` as needed), group the site copyright (`© YYYY <Site>. All rights reserved.` + optional `LegalLinks`) and the protected New API attribution (`© YYYY New API. All rights reserved. Designed and developed by the project contributors.`) together in **one single copyright block** instead of splitting them left vs right with `footerAddon` (`SiteAge`) stranded in the center. Pair cleanly with `footerAddon` (e.g., on desktop: unified copyright block on one side and `SiteAge` on the other, or both cleanly centered together; on mobile: cleanly stacked centered), keeping the protected `New API` link, custom `footerHtml` mode, and existing seamless glaze background unchanged.
- Acceptance: unit tests in `web/src/features/home/__tests__/homepage.test.tsx` and Playwright assertions in `e2e/web/tests/homepage.spec.ts` verifying (1) hero non-interactive copy/readout has `user-select: none` and `pointer-events: none` while action links keep `pointer-events: auto` and clicking over the headline/readout ignites the kiln effect without creating a text selection, and (2) both copyright notices live inside the same unified footer block with balanced layout at 1440px and 375px in light and dark themes. Owner: `wAC:pY` (R57 `home` owner).
- R59c (Mobile touch ignite feedback): Split desktop hover cursor ring (keep `pointer: fine` only) from click/tap ignite effects. Allow `touch` and `pen` taps on `.kiln-hero` (excluding interactive `a, button` and distinguishing quick tap from vertical scroll/drag by movement threshold, e.g. <=10px) to trigger both the `GlazeCanvas` heat burst + temperature rise and a dedicated `.kiln-click-glow` ripple mounted outside the `pointer: coarse`-hidden `.kiln-cursor` container (still honoring `prefers-reduced-motion: reduce`). Never block native vertical scrolling.
- R59d (Eliminate mobile scroll flicker): In `web/src/features/home/components/glaze-renderer.ts` and `glaze-canvas.tsx`, guard `resize()` so `canvas.width`/`canvas.height` are only reassigned when target pixel dimensions actually change (avoiding forced WebGL buffer clears during mobile address-bar resize), and immediately draw the current frame synchronously after any resize. Enable `preserveDrawingBuffer: true` on the WebGL context and promote `.kiln-glaze` to a stable GPU layer (`transform: translateZ(0); backface-visibility: hidden`) so 24fps throttling and mobile compositor scroll repaints never flash blank frames. Include mobile WebKit/Chromium Playwright verification at 375px confirming tap ignites without text selection and scrolling produces no blank/flashing canvas frames.

## R54b — Root restore endpoint for soft-deleted users (user, 2026-12-12)

R54's account deletion already soft-deletes the user and revokes token authentication, but the root HTTP restore operation is missing. Add a Root-only management endpoint that restores a specifically selected soft-deleted account through the existing user-management authorization and database lifecycle. The endpoint must not reveal soft-deleted accounts to non-root callers. Record a durable security-audit event identifying the acting Root and target user without secrets, and make restoration plus its audit record atomic where the existing audit outbox supports it. Restoring the account must not revive any pre-deletion browser session, personal access token, or API token; retained API-token rows should remain disabled and caches invalidated. Preserve account data and its configured status. Apply current OWASP ASVS and Authentication/Session Management/Logging guidance, including fresh re-authentication for the sensitive restore action using the existing target-bound proof mechanism.

Acceptance: focused HTTP tests prove Root can restore a soft-deleted user, non-root callers and missing/wrong-target/expired proof are denied, active/nonexistent targets follow the established API error contract, restore audit has the correct actor and target, and pre-deletion browser sessions, PATs, and API tokens remain revoked after cache hydration; database integration covers SQLite, MySQL, and PostgreSQL. Include failure/rollback coverage proving an audit persistence failure cannot return a successful restore.

## R60 — release runs are never cancelled to free a slot (user, 2026-12-13)

The docker-fork.yml publish of a normally running release with no failed step MUST NOT be manually cancelled, especially run 49008795204, even when main has moved on. Keep `concurrency.cancel-in-progress: false` on release/main events so a new merge queues naturally behind the running publish. Release status and logs are read-only observations; the root owns Git and release actions.

## R60–R62 (user, 2026-12-13)

- R60 (user: "渠道卡片 并发数你读的到实时的并且没问题就直接显示 … 不要显示任何文本在那里 要么就是正确的1/10 黑色 过期了就显示蓝色紫色 … 不要显示什么无法展示已过期的文本在渠道卡片上面"). On channel cards the concurrency reading is only the number `live/limit`. Fresh readings use the normal foreground colour. A stale or unavailable reading keeps the last known number in a blue/purple tone, with the reason only in the tooltip/aria-label. No visible "无法展示" / "已过期" / "Unavailable" / "Stale" text anywhere on the card. Owner wAC:pJ (channels area); extends R41.
- R61 (user: "渠道详情 那个模型状态 除了显示 输入token 输出token 总Token 请求数 最后使用 这些信息 能不能把模型广场那个模型状态5个小条也给搬过去"). In the channel details drawer, each model's status block also shows the five model-square status bars (24h/12h/6h/1h/10min success rate) with the same tooltip. Reuse the model-square component and data source; do not add a second computation. The bars are scoped to this channel's requests for that model. Owner wAC:pJ.
- R62 (user: "为什么我现在主页打开加载 他那个进度条过完还会有白屏的情况排查一下原因 为什么主页加载总是会慢 以10000倍给我下去优化"). Measure first, then fix. Record the homepage load waterfall on production (HTML, JS/CSS chunks, fonts, `/api/status` and other startup calls, glaze shader init) at desktop and 375px. Find what renders white after the progress bar ends (route chunk still loading, data fetch blocking first paint, font or canvas init), and remove it. The page paints immediately with the inline loader, the route chunk is preloaded, and startup API calls are not on the critical path. Hashed assets get long-cache plus compression. Acceptance: before/after timings for first contentful paint and full interactivity in the PR, and no white frame between the loader and the page (Playwright screenshot sequence). Owner wAC:p1A (frontend load performance; coordinates with wAC:pY, which owns the home components).
- R62 measurement clarification — user, 2026-12-13: p1A owns isolated loader/route preload/build/cache work; pY retains homepage component and shader ownership. Hosted desktop/375 Chromium/WebKit captures must record FCP, first actionable link, request waterfall, screenshot sequence, and first `canvas[data-ready=true]` after initial resize/draw; record WebGL context-loss state, viewport/DPR, and the renderer pixel cap (160,000 mobile / 260,000 desktop) separately from measured timings. The existing shader targets 24fps; source configuration is not a production timing result.
- R62 release request — user, 2026-12-13: PR #148 at `ad3ac1a55952af81743308fe3869d48444c3d653` reports all checks passing. Run one fresh-session, bug-only review of the complete PR diff; resolve any findings, then merge and follow the `docker-fork.yml` release to its actual result. Preserve other owners' WIP.
- R63 (user, 2026-12-13: "多key管理 从上游同步模型 每个key就不能有一个全选取消全选的按钮吗 所有key就不能再有一个全选和取消全选的按钮吗"). In the multi-Key manager's sync-from-upstream model selection (added by #106), each Key's model list gets Select all / Clear buttons. A global Select all / Clear above all Keys applies to every Key's fetched models. Both buttons respect the current search filter, so only visible models change. Nothing is saved until Save, and the existing per-Key results and saved scopes are unchanged. Owner wAC:pJ (channels area). Vitest plus a Playwright case.
- R63b (user, same session: "我拉取下来我选择完我点击完成保存了 为什么这个弹窗不会自动消失"). After the per-Key model sync selection is saved successfully, the dialog closes by itself and shows a success toast; the manager list refreshes. On a save error, the dialog stays open with the error. Regression test for both paths.

## R64–R65 (user, 2026-12-13)

- R64 (user: "网关拦截了错误响应消息返回给客户端 网关的通用日志还看不到上游给的错误响应消息 … 甚至在测试渠道链接也是一样"). Clients keep receiving the sanitised error with the original status code (`service.PrepareSafeClientError`, unchanged). Admins also see the upstream's original error response: status, the upstream error code/type/message and a bounded body excerpt (e.g. 4 KiB, secrets redacted). It is stored in the usage/error log under `other.admin_info.upstream_error`, so ordinary users never get it (`LogOther.SetAdmin`). It is shown in the usage-log detail and the error monitor for admins, and in the channel test result detail. One capture path is reused by relay and channel test, with no second store. Owner wAC:p14 (usage-logs area) for capture and log display; wAC:pJ for the channel test display.
- R65 (user: "测试渠道链接 直接把响应结果放在那 把详情按钮去掉 直接点击响应结果就能弹窗详情框"). In the channel test dialog table, the result column shows the response result text directly (a truncated single line, with upstream error text for failures per R64). The separate Details button is removed. Clicking the result cell (keyboard accessible) opens the existing detail dialog. Owner wAC:pJ.

## pJ release and CPA follow-up (2026-12-14)
- #155: Keep CPA node saving independent of credential listing and report save outcomes accurately, preserving form input on failure.
- #153 and R58: pJ owns release latest handling and Electron distribution license preparation. Require verified downloads and exact image SHA, preserve license assertions and running releases. Track fresh releases against the #118, #134 and #149 failure cases without rerunning those releases.

## R66 (user, 2026-12-14)

- R66 (user: "为什么保存审计密钥要依赖这个？？不是有站内API密钥列表吗？？？不能改成直接选？？？" / "我要是轮换密钥还得重新配不成？？" / "直接调用选择我创建的key不就行了吗"). The site-model review plugin (request plugin `review`, `setting/request_plugin_setting/review.go`) stops asking for a pasted API key. The admin picks one of their own site API keys (tokens) from a dropdown, and the plugin stores only that token's ID. At review time the server loads the token by ID and calls the site relay with it. Consequences: saving no longer needs CRYPTO_SECRET/SESSION_SECRET; rotating or regenerating the selected key needs no plugin change, because the plugin reads the current key by ID each time; a deleted, disabled, expired or exhausted token makes review fail closed with a clear admin-visible reason and a prompt to pick another key. Only tokens owned by the saving admin are selectable; the token key itself never reaches the plugin config or the browser. No compatibility path for the old pasted/sealed review key (user: "不要做什么兼容旧密钥加载啥的东西 站内有的东西就引用啊"): remove the pasted-key field, its sealing code and its stored envelope; a config without a selected token simply has review unconfigured. When done, tell the user exactly which settings to change. Tests: save without CRYPTO_SECRET succeeds; key rotation takes effect without re-saving; deleted/disabled token fails closed; another user's token ID is rejected; frontend dropdown in 7 locales. Owner wAC:pY.

## R60 merge blockers found on main 2bf7978bf (p2, 2026-12-14)

R60 (channel card concurrency display) still is not in main: on `2bf7978bf` every one of its 11 paths is clean versus `e4eafd949`, `channel-concurrency-number.tsx` does not exist, and neither `numericOnly` nor `lastKnownById` appear. R60 cannot be merged as delivered; two gates are red and both are fixed by `p2-r60-source-fixes.patch` in `E:/MyNewProjects/Temp/new-api-reset-20261212/`:

- Typecheck: `channel-concurrency-context.tsx(125,9): error TS2322: Type 'string | undefined' is not assignable to type 'string'` — `toIntlLocale` returns `string | undefined` but `ChannelConcurrencyNumber` declares `locale: string`. Only reachable through R60's own `numericOnly` branch, so neither tree exposed it alone.
- Frontend format gate: `channel-concurrency-context.tsx` and `channel-concurrency-number.tsx` both fail `bun run format:check` (import order and line breaking). The other seven R60 files pass.

Add `p2-r60-newtests.patch`: a new standalone `channel-concurrency-reading.test.tsx` (8 cases) covering the interface locale reaching the number formatter (`de` grouping, `zhCN` not throwing), a stale live sample keeping its own cap instead of the retained one, no invented cap for unlimited or retained zero, and scope staying in the tooltip. The delivered `use-channel-concurrency.test.tsx` is unchanged. On a clean `origin/main` worktree with R60 plus both patches: 35/35 vitest across the two files, typecheck 1,735 files clean, format clean on the 11 changed files, lint clean. Mutating `if (props.numericOnly)` to `false` fails all 8 new cases, so they really exercise the card branch.

`review-r60.md` findings F1, F3 and F4 are stale or intended: F1 is already implemented with a test, F3 already has a `numericOnly: false` badge case at `use-channel-concurrency.test.tsx:746`, and F2's first paint matches the "keep the last number" requirement. Remaining out of scope: Playwright (`key-concurrency.spec.ts` needs `E2E_APP_BINARY`), and the pre-existing `channel-details-entry.test.tsx` "places only the type icon" timeout, which also fails on pure `origin/main`.

R64 still is not in main (`service/upstream_error_capture.go` absent, no `UpstreamErrorFromContext`, `channelTestDiagnosticFields` still returns only the three old keys), so R64+R65 keep shipping as one group.- R67 (user: "经过模型审查的日志要标记 并且支持直接筛选审查模型的日志条目 同时支持筛选审查模型跳出来的异常日志条目"). Usage logs show a "Model reviewed" mark on every entry the site-model review plugin checked, with the verdict (passed / flagged / review failed). The usage-log filters gain "Model reviewed" (all entries the review model checked) and "Review flagged" (entries the review model marked abnormal, plus review errors when fail-closed). Admin-only; ordinary users never see review marks or filters, same rule as the existing "Suspect hit" badge. The filter is served by the log API with an indexed column or existing admin_info field, not by client-side filtering of one page. Reuse the request-plugin result already recorded in admin_info.request_plugins and the #114 log viewer; do not add a second review record. The security audit center must show the same thing (user: "安全审计中心必须确保这些"): its event list marks model-reviewed requests with the verdict, and offers the same "Model reviewed" and "Review flagged" filters, each entry linking to the shared raw-request viewer. Both pages read one source (admin_info.request_plugins), so a mark or filter never disagrees between them. Builds on #114; start from main after #114 merges. Owner wAC:pY (same group as R66).

## R68–R70 (user, 2026-12-14)

- R68 (user: "CPU负载的问题 限流器有没有办法 就算CPU负载满了也不要返回给客户端503 保持一直连接 等负载慢慢下来再慢慢放行？？做成动态的？？"). When the gateway is CPU-overloaded, admission control queues new requests instead of answering 503: the client connection stays open, requests wait in a bounded FIFO queue, and they are released as load falls, with a dynamic concurrency limit driven by measured CPU/latency (AIMD-style: raise the limit slowly while healthy, cut it quickly under overload). Waiting requests keep the connection alive (streaming clients get the normal stream once admitted; no fake bytes that break the protocol). Bounds: a maximum queue length and a maximum wait (both configurable); only when a bound is exceeded may the gateway reject, and then with 429 + Retry-After, never a bare 503. Queue depth, wait time and current limit are visible to admins. Tests: overload makes requests wait then succeed instead of 503; limit adapts up and down; queue bound and max wait enforced; client disconnect while waiting frees the slot. Must not reintroduce a second concurrency source (R42/R45). Keep the old behaviour behind a setting (user: "这个保留旧逻辑 支持在设置开关吧 默认打开"): an admin setting "Queue requests under CPU overload" switches between the new queueing admission (default ON) and the existing immediate-reject path; switching takes effect without restart, and tests cover both modes. Owner wAC:p1A.
- R69 (user: "明明模型定价没问题 一个请求预扣款能给我干到400刀"). A single request pre-deducted about $400 although the model price is correct. Billing task: read `.agents/rules/billing.md` first. Find the request in production logs, reproduce the pre-consume estimate (input tokens estimate, max_tokens / max_output_tokens defaulting, group ratio, model ratio, completion ratio, per-request price, tiered/cache pricing), identify which factor blew up, and fix it so pre-consume never exceeds a sane cap derived from the request. Red test first with the real request shape. Read-only investigation first; no production data changes. Owner wAC:p1S.
- R70 (user: pasted an error log with request ID 202612132009597173062368268d9d6SD1DXMHb, path /v1/responses, model 未知, "上游返回 status_code=503, Service Unavailable", raw request "未读取请求正文", "啥信息都没有 调用的模型也没有"; "为什么总是能看到很多错误条目"). Error log entries that the gateway produces before reading the body (overload shedding, early rejects) must say so: they are labelled as gateway rejections with the reason, not as "上游返回", and they record the model when it can be read cheaply (or say "rejected before reading the request"). Find why many such entries appear (likely the CPU-overload 503 path, see R68) and report counts by cause. User decision ("这种无效的空日志我感觉没必要筛选显示出来"): such empty early-rejection entries are not written to the general usage logs at all and get no filter; the gateway keeps per-cause counters (shown on the admin status/monitor page) instead, and requests that did reach an upstream keep their normal log entry with the real upstream error (R64). Owner wAC:p1A (same area as R68).

## R71 (user, 2026-12-14)

- R71 (user: "现在还不支持轮换密钥……新旧密钥并存、一键重新加密 …… 做"; concern: "我要是轮换或者机器数据异常丢失只备份了一些没备份这两把钥匙我岂不是一辈子解不开"). Support rotating the secret-box key without losing stored credentials. (1) Old and new keys coexist: `CRYPTO_SECRET` is the current key; `CRYPTO_SECRET_PREVIOUS` (one or more, comma-separated) are read-only fallbacks. Every sealed value records which key sealed it (a short key fingerprint in the envelope), so opening uses the right key directly instead of trial decryption. (2) One-click re-encrypt: an admin action (step-up proof, audited) re-seals every stored secret (account credentials, CPA management keys, proxy store secrets and any other secret-box user) with the current key in batches, resumable and idempotent, and reports progress and failures. (3) Status: the admin page shows the current key fingerprint, how many stored secrets are still on each old key, and warns when nodes report different current-key fingerprints (all nodes must share one key). After re-encryption reaches zero old-key rows, the admin may remove `CRYPTO_SECRET_PREVIOUS`. (4) Never log or return key material; fingerprints are one-way. Tests: data sealed under the old key stays readable during rotation; re-encrypt moves every row to the new key; interrupted re-encrypt resumes; unknown key fails closed with a clear message; node fingerprint mismatch is reported. Document the rotation and backup procedure for the user. Owner wAC:pR (same domain as the encrypted proxy stores in #102).

## R72 (user, 2026-12-14)

- R72 (user: "渠道编辑 支持的上游端点 下拉菜单显示不全 没有自适应宽度"). In the channel edit drawer, the "supported upstream endpoints" dropdown cuts off its options. The menu must size to its content (at least the trigger width, growing to fit the longest option up to the viewport edge, wrapping or truncating with a full-text tooltip only beyond that), on desktop and on mobile, in light and dark themes and all 7 locales. Playwright screenshot evidence before and after. Owner wAC:pY.

## R73 (user, 2026-12-14)

- R73 (user: "将gatewaycheckin的签到逻辑给我搬过来 …… 这个应该和渠道绑定的 渠道支持设置站点类型 然后签到支持在渠道详情侧边弹窗看 并且侧边弹窗要有签到检查和签到按钮 定好计划 做好耦合"). Port the check-in logic of `E:\MyNewProjects\WebProjects\azurekiln-gateway-checkin` (Node: `server/engine.js`, `server/gateways/*`, `server/scheduler.js`; site types Sub2API and New API; status query, manual check-in, renew/re-login, daily scheduled check-in with random delay) into new-api as a channel feature, not a separate system. Coupling rules: (1) the channel gets a "site type" setting (none / Sub2API / New API) stored on the channel record; the check-in site address defaults to the channel base URL; (2) check-in credentials reuse the existing secret box and accounts/credential store (R71 rotation applies), no new encryption scheme; (3) the channel details side drawer shows the check-in state (last check-in, result, next scheduled time, balance/quota if the site reports it) with "Check status" and "Check in" buttons; (4) scheduled check-in runs in the existing new-api background task framework, multi-node safe (one node runs each job via the existing lock), logged in the existing logs/audit, never a second scheduler; (5) results feed the existing channel balance display where applicable. Deliverables first: design.md and implement.md under a new child task, written after reading the whole checkin repo and the new-api channel, accounts, secret box and task code, listing every coupling point with file:line; root pN reviews the design before code. Owner wAC:p14 (after R64).

## R74 (user, 2026-12-14)

- R74 (user: "不依赖wireguard部署多节点的话有没有其他办法 并且有没有办法能够做到一个域名打进来然后分流器进行分流负载均衡" / "我可以一台2C2G的主服务器负责记录日志计费等信息 其他都可有可无 就是我可能今天加这个 下个月加另一台 一直换 部署也简单的" / "也不用老是去换域名一个域名就可以随机打到我多个节点"). Multi-node deployment without WireGuard, behind one domain. Shape: one main 2C2G server holds the database, Redis, logs and billing; worker nodes are disposable and can be added or removed any month with one compose file and an env file. Workers reach the main database and Redis directly over the public network with TLS, strong passwords and a firewall allowlist of node IPs (no VPN). One domain spreads traffic across all live nodes (Cloudflare Load Balancing with health checks, or the free option of several proxied DNS records), and a node that goes down drops out without a domain change. Deliverables: a design note comparing the options (cost, health checks, failover, streaming/long requests, what crosses the network per request and the latency it adds), a worker `docker-compose.worker.yml` + `.env.worker.example` (same SESSION_SECRET and CRYPTO_SECRET as main, NODE_NAME, TLS DSNs), a health endpoint suitable for the load balancer, and a step-by-step "add a node / remove a node" guide in Chinese. Cross-region follow-up (user: "我us2台 hk2台 …… 数据库直接暴露在公网不好吧"): the database and Redis are never exposed to the public internet. The design compares (a) a zero-config mesh (Tailscale, or self-hosted Headscale) where DB/Redis listen only on the private mesh address and a new node joins with one auth-key command, (b) Cloudflare Tunnel/Access TCP with no open port, and (c) TLS with client certificates plus an IP allowlist; it recommends one for 2 US + 2 HK workers. It also measures and minimises the per-request cross-region round trips (worker-side caches for token/user/channel, batched quota updates, asynchronous log writes; only the R42 Redis lease stays on the request path) and states the expected first-token delay for US and HK workers against the main server. One domain uses Cloudflare load balancing with health checks and, where available, geo/proximity steering so US users hit US workers and HK users hit HK workers. Cost (user: "我不想花钱"): the recommended setup must cost nothing beyond the servers: Cloudflare free plan only (no paid Load Balancing), no paid tunnel or mesh tier. Free option detail (user asked about several proxied A records): document that Cloudflare spreads requests across the records roughly at random, not evenly, not per user and not by region; build the health check into new-api itself (user: "这个所谓的小脚本能不能继承进newapi"), not a separate script, on top of the existing instances page (user: "newapi不是有那个实例吗 / 那个实例页 / 实例页改一下添加每个实例的ip / 然后在有一个设置页面绑定cloudflare的api信息 不就好了吗"): reuse `controller/system_info.go` (`ListSystemInstances`, stale-instance cleanup), `/api/system-info/instances` and `web/src/features/system-info`, no new "Nodes" page. Phase 1 ships before the edge-node work and also serves today's nodes: (a) every instance reports its public IP (detected at start, overridable by env) and the instances page shows it; (b) a settings page binds the Cloudflare API token, zone and record name (token stored with the secret box, never returned to the browser, with a "test connection" button); (c) the main server checks each instance every minute and removes or restores that instance's proxied A record. Details: the main server keeps the instance list (each worker reports its public IP), checks each worker health endpoint every minute in the existing background task framework (runs on the main server only), and removes or restores that worker's proxied A record through the Cloudflare API, so a dead node stops receiving traffic without manual edits. The Cloudflare API token and zone/record name are set in the admin console and stored with the secret box (R71). The instances page shows each worker's health, DNS record state, last check and link/queue state, with manual "take out of rotation" and "put back" buttons; every DNS change is written to the audit log. Flapping is damped (N consecutive failures to remove, M successes to restore), and the last healthy record is never removed. Link outages and no private network (user: "问题是hk us跨区总是断所以我才想着不考虑组网问题"): the HK–US link drops often, and the user does not want any mesh/VPN. Primary design: worker nodes hold no database or Redis connection at all. A worker talks to the main server only over HTTPS through Cloudflare (the same public domain path the users take, which survives the HK–US link problems), authenticated with a per-node credential issued and revocable in the admin console. The node credential is bound to one entry in the existing instances list (user: "这个接口必须和实例所绑定吧。。不能说不在实例列表的也给写数据吧"): the admin creates or approves the instance first, the credential is issued for that instance only, and every node API call is checked against it. A caller that is not an approved instance, an instance that was deleted or disabled, or a credential used from a different instance gets 401/403 and can neither read snapshots nor write logs, billing or leases; every record it writes is stamped with its instance ID; deleting or disabling an instance revokes its credential at once. Tests cover each of these refusals. Enrollment (user: "不要加入码这种东西。。。不是多节点必须配SESSION_SECRET吗"): no join code. A worker is configured with the main URL, the edge-node mode flag, its NODE_NAME and the same SESSION_SECRET as every other node, as multi-node deployments already require. The user's rule ("多节点让 SESSION_SECRET和主节点保持一致就行了 …… 连上主节点了就不验证SESSION_SECRET了 …… 尽可能灵活又保证安全"): SESSION_SECRET is checked once per connection, not on every call. On connect the worker answers a challenge with an HMAC keyed by a SESSION_SECRET-derived node key (the raw secret never crosses the network); the main server then issues a short-lived node session token bound to that instance name, which the worker renews automatically before expiry. Later calls carry only that token over HTTPS. Disabling the instance revokes its tokens at once; a worker whose token expired or was revoked simply repeats the handshake. The first valid call from a new node name creates its entry in the instances list, the same way nodes appear there today. Binding to the list: the admin can disable a listed instance, after which every call under that name is refused (a disabled entry stays in the list as a block, so a running worker cannot re-register itself by heartbeat); deleting is only allowed for an instance that is disabled or offline. Channel upstream keys in the snapshot are encrypted with a key derived from SESSION_SECRET in addition to HTTPS. Workers serve only the relay API (/v1 and the other model endpoints); the admin console, login and settings stay on the main server. The main server exposes a small node API: fetch token/user/channel snapshots (with change cursors), acquire/renew/release concurrency leases, and ingest batched usage logs and billing records idempotently by request ID. Mesh, Cloudflare Tunnel and DB exposure become non-goals. The design also compares the user's alternative ("把所有请求打进来然后直接在newapi层负载均衡到挂载的节点"): the main server stays the only entry and forwards each upstream call through a mounted worker (worker as a thin relay/egress, reusing the #102 proxy management where possible). State for each option: main-server CPU and bandwidth per request (the 2C2G limit), extra hops and first-token delay, what breaks when the HK–US link drops mid-stream, and egress IP diversity. It also answers whether k0s/Kubernetes is needed (user: "这个跟k0s有什么关系"): expected answer no, since a cluster across unstable HK–US links needs an overlay network and does not remove the shared-state problem. (1) Transport (user: "跨区动不动就udp断 hk也封udp 然后tcp连接也不稳定"): no UDP anywhere; worker to main is HTTPS over TCP 443 to the nearest Cloudflare edge only, so the long HK–US leg runs on Cloudflare's network. Every worker call is short and safe to retry (idempotency key per call, bounded timeouts, jittered backoff), nothing depends on a long-lived connection staying up, and a TCP reset mid-call never loses or duplicates a charge, a log or a lease. Tests inject connection resets and timeouts on every node API call. (2) A worker keeps serving through a link outage of at least several minutes: token, user and channel data from a local cache; usage logs and billing written to a durable local queue and replayed exactly once when the link returns (idempotent by request ID, no double charge, no lost charge); quota checked against the cached balance with a small bounded overdraft the admin sets. (2b) Concurrency for edge workers (user: "并发的问题怎么解决 多节点的有解决方案了吗"): workers have no Redis, so the main server stays the single lease source. Evaluate slot allotments: the main server leases a worker a small batch of slots per pool for a short TTL (sized by that worker's recent demand), the worker admits locally up to its allotment, renews it in the background and returns unused slots; the main server never allots more than the pool limit in total, and slots of a worker that stops renewing come back only after its allotment TTL, so a link drop can delay reuse but can never over-admit. Compare with one lease call per request (simpler, one round trip per request). User decision ("我要求绝对精确也绝对灵活 无限制并发的key 无限制并发的渠道就不要跨区往返了"): limited pools use one lease call per request to the main server (exact and flexible: any worker can take any free slot at once; no allotments); release is sent immediately when the request ends, off the client's path; long streams renew in the background. Unlimited Keys, channels and groups make no lease call at all, so they add no cross-region round trip; the worker decides this from its synced snapshot, and a pool switched from unlimited to limited takes effect on the next snapshot change (seconds). The design states the one remaining edge case honestly: if the link drops mid-stream and renewal fails past the lease TTL, the main server must choose between freeing the slot (possible over-admission) and holding it until the worker reports back (possible under-use); default is to hold it, and the admin page shows such held leases. (3) Concurrency during an outage: each pool may be split into fixed per-region shares, each enforced by that region's Redis, so every share still has exactly one lease source; with no split configured the worker fails closed for that pool. (4) The admin page shows each worker's link state, queue backlog and last replay. Tests simulate the link dropping mid-request and mid-stream. Must keep R42 multi-node rules (one Redis lease source per pool, no per-node admission state). Design first; root pN reviews before code. Owner wAC:p1N (after #114 and #124).

### R74 混合部署兼容性（用户补充，2026-12-16）
- 每次心跳重新读取 INSTANCE_PUBLIC_IP，首次即显示，换地址时覆盖旧值，移除或失效时清除旧值，来源 env。DNS 轮换关闭或设置读取失败时不发起外部探测、不发布旧探测缓存、不执行轮换。

- 新增的 HTTPS 边缘节点模式由每台机器显式启用。原有主节点、`NODE_TYPE=slave` 和未启用转发的机器沿用现有默认行为，无需迁移配置。开启 DNS 轮换、配置公网 HTTPS 域名或加入另一台边缘节点都不切换现有节点的模式。
- 保留 WireGuard 内网 `CONSOLE_FORWARD_MASTER_URL` 的原协议、固定私网 IP 和显式端口，兼容直连及经另一台节点 TCP 转发。公网 HTTPS 来源与内部 HTTP 跳点各自校验，保留原有可信来源和签名要求。控制台仍按原配置转发，模型请求仍由本机处理。
- 旧节点继续使用已有私网数据库、日志库、Redis、同步和租约配置。新边缘节点的 HTTPS 连接独立配置，不改写旧地址，不要求数据库或 Redis 对公网开放。新模式连接失败时不得自动降级为明文连接。
- 验收使用合成配置，覆盖未配置转发、WireGuard 直连、经中间节点自定义端口、私网 HTTPS、外部 HTTPS 与内部 HTTP 并存。启用边缘模式时还需验证同一主节点同时服务旧节点与新节点，分别断开、重连任一节点不改变另一节点的路由和配置。

## R75 审计链换密钥后的处理（2026-12-14，owner pR，并入 R71）

用户看到审计中心显示「未验证 / Audit chain secret changed」。原因：审计链用 CRYPTO_SECRET（未设时用 SESSION_SECRET）签名；密钥一变，旧链段无法用新密钥验证。这不是篡改。

验收：
- 提示要区分两种情况：没有配置持久密钥（unstable_secret），以及密钥已更换（secret_changed）。分支 fix/audit-chain-reasons-20261214 已在做文案拆分。
- R71 新旧密钥并存期间，验证器用旧密钥验证旧链段，用新密钥验证新链段，状态显示正常。
- 旧密钥已丢失时，管理员可以执行「开启新链段」：需要 step-up 验证，写入一条审计事件；旧链段标记为「由旧密钥签名，无法验证」，之后的新行正常验证。
- 页面上的说明文字讲清楚：这是密钥变化，不是数据被篡改。

## R76 违规证据完整保留（2026-12-14，owner pY，与 R67 一起做）

用户原话：「我这两张表清掉被审计记录的疑似违规请求不能被清空」「必须完整保留证据，完整保留用户的请求原始日志」。

现状：审计行（audit_logs：谁、何时、IP、路由、原因）独立存在；审计详情里的原始请求只是按 request_id 链接到 log_request_details。用户执行 `TRUNCATE log_request_details, log_request_content_protections` 后，原始请求就没了。

验收：
- 疑似违规请求（模型审查拒绝/标记、带 request_id 的安全审计事件）在判定时，把完整原始请求（未截断、未脱敏的原文，以及请求头摘要、模型、令牌、用户、IP、时间）复制到审计自有的证据表。证据表在主库，不在 LOG_DB。
- 证据的哈希写入审计链。证据不受日志保留策略、日志清理、清空 log_request_* 表的影响。
- 证据只能在安全审计中心删除：需要 step-up 验证，删除动作本身写一条审计事件。
- 不引入新的密钥依赖：不用 CRYPTO_SECRET 加密证据，换密钥不会让证据打不开。证据只有 root 可见。
- 安全审计中心详情直接展示证据原文，可以导出。
- 测试：清空 log_request_details 和 log_request_content_protections 之后，证据仍然完整可查。三库 CI。

## R77 每个账号的调用用量统计（2026-12-14，owner p1A）

用户原话：「每个账号也要有自己的调用用量统计」。

验收：
- 经过账号池渠道的每个请求，都在日志里记录所用的账号 ID。
- 账号页按账号展示：调用次数、成功和失败次数、输入/输出 token、费用、最近使用时间，支持按时间范围查看。
- 使用日志可以按账号筛选。
- 动计费相关代码前，先完整读 billing.md。

## R78 凭证管理页 UI 整改（2026-12-14，owner pJ）

用户原话：「全部都是 UI 层的问题」。验收标准是对齐渠道管理页。
- 和渠道管理页一样支持列表和卡片两种视图，并记住所选视图。
- 行操作做成图标按钮；更多操作放进二级菜单，样式对齐渠道管理。「刷新用量」改成图标按钮，不许把行撑高。
- 标题是账号（邮箱或名称），副标题是凭证文件名。CPA 现在是反的，要倒过来。
- OpenAI/Codex 显示 5 小时和 7 天两个用量窗口，不能只有一条「主要用量窗口」。详情里的用量条放在最顶部。
- 刷新后的用量要保存。网页刷新后显示上次结果和获取时间，有快照就不能再显示「尚未获取用量」。按间隔自动刷新。
- 上游错误（如 rate_limit_error）标红，长文本截断，悬停或展开看全文，任何宽度下都不能重叠。
- 状态要细化：生效、已禁用、错误、限流冷却（显示到期时间）、令牌过期/需要重新授权、额度用尽、刷新中，各配颜色。
- 在凭证管理页直接启用/禁用 CPA 凭证。
- 账号支持隐藏，和渠道一致：筛选标签为「全部 / 已启用 / 已禁用 / 已隐藏」。「全部」「已启用」「已禁用」都不包含已隐藏的账号，隐藏的账号只在「已隐藏」里出现。
- Grok 支持查询用量。
- 详情里不要列出 `_token_version`、`access_token`、`id_token` 这类「已配置」字段清单。改为展示有用的信息：邮箱、套餐、组织、到期时间、令牌剩余有效期、最近刷新时间。
- 服务器没有配置 CRYPTO_SECRET 或 SESSION_SECRET 时，添加 CPA 现在只弹一个「验证失败」，用户看不懂。改为：
  - 打开页面时就显示横幅：「服务器未配置 CRYPTO_SECRET 或 SESSION_SECRET，无法加密保存凭证。请在部署环境变量里设置，然后用 docker compose up -d 重建容器（docker restart 不会读取新的环境变量）。」
  - 保存失败时也给出同样的明确原因。后端返回专用错误码，前端按错误码显示，不许笼统地报「验证失败」。
  - 所有依赖这两个密钥的保存入口统一用这个错误码和文案：CPA 管理密钥、账号凭证、代理、审查插件等。
- 验证：Playwright 在桌面宽度和 390px 下截图，无重叠；补 vitest。

## R79 对齐 sub2api 的账号管理功能（2026-12-14，owner p1A，在 R77 之后）

用户原话：「测试连接、查看统计、定时测试、重新授权、刷新令牌、创建 Spark 影子账号、设置隐私等等的功能」，以及「sub2api 的那些账号登录都移植好了吗」。
- 先对照 sub2api 列出差距清单交给 pN，再动手。参考 `E:/MyNewProjects/Temp/azurekiln-gateway-checkin-sub2api-research-20261206` 和任务 12-12-sub2api-pool-platforms-and-antiban。
- 逐项实现：测试连接、统计、定时测试、重新授权、刷新令牌、Spark 影子账号、隐私设置，以及差距清单里的其他项。

## R69 补充：不靠日志，直接在代码层排查（2026-12-14，owner p1S）

用户原话：「我日志表都清空了，就不能排查代码层问题吗」。不等日志。
- 列出所有预扣额度的计算路径：没有 max_tokens 时的默认输出估算、长上下文和 1M 档位、阶梯计价、按次计价、n 和多候选、图片/音频/视频、分组倍率、缓存倍率、渠道和模型倍率叠加、Responses/Claude/Gemini 各格式的估算差异、重试和多次预扣。
- 对每条路径算出最坏情况的预扣金额，找出在定价正常的情况下仍能算到几百美元的输入组合，先写复现测试（红）。
- 修复：预扣用合理上限估算，按实际用量结算后退差。保证一次请求的预扣不会离谱，同时不让用户透支。
- 动手前完整读 .agents/rules/billing.md。

## R80 多密钥管理：每个 Key 只有一个「编辑」弹窗（2026-12-14，owner p14）

用户原话：「直接有一个编辑，编辑名称、密钥、备注、上游协议……还有 key 并发上限、key 模型列表，一个弹窗不就好了吗，搞那么多弹窗干嘛」。
- 每个 Key 一个「编辑」入口，在同一个弹窗里编辑：名称、密钥、备注、上游协议、并发上限（含所属并发池：继承渠道 / 独立上限 / 命名分组 / 不限）、模型列表。一次保存。
- 去掉现在各字段各自的小弹窗。
- 上游协议不在列表里显示，只在编辑弹窗里切换。
- 密钥字段默认不回显明文，留空表示不改；填了才替换。
- 保存是原子操作：任何一项校验失败，整体都不生效，并指出是哪一项。
- 补 vitest 和 Playwright，桌面和 390px 都要覆盖。

## R81 模型路由页显示已从所有渠道移除的模型（2026-12-14，owner p14）

用户原话：「我在所有渠道移除了模型，模型路由页还是能看到，点击显示没有可用密钥」。
- 找出模型路由页的模型列表来源（abilities 残留、模型元数据、价格表或缓存），以及渠道移除模型时哪一步没清理干净。
- 修复：没有任何启用渠道提供的模型不在模型路由页出现。如果出于管理需要必须保留，只能放进单独的筛选里并标明「无渠道」，不能混在正常列表里。
- 先写复现测试：在所有渠道移除某个模型，断言它从列表消失。三库 CI。

## R82 拦截日志独立入审计库（2026-12-14，owner pY，与 R76 合成一个交付）

用户原话：「拦截日志页加载那么慢，我都说了，单独记录特殊的拦截日志到审计库，要求保留完整的原始请求日志」。

现状（origin/main model/interception_log.go）：拦截日志页查的是 LOG_DB 的使用日志表，条件是 `other LIKE '%request_plugins%'`，最近 7 天，有扫描上限，然后在 Go 里逐行解析 JSON。所以页面慢，而且日志一清，拦截记录也跟着没了。

验收：
- 每次拦截（请求插件、审查模型、风控规则等）发生时，写一行到主库自有的拦截表。字段有：时间、request_id、用户、令牌、IP、模型、渠道、拦截类型、规则或审查结论、原因，以及完整原始请求。证据规则同 R76。
- 拦截日志页只查这张表。按时间、用户、模型、类型建索引，服务端分页，不再 LIKE 扫日志表。
- 清空或过期使用日志不影响拦截记录。用测试证明。
- 页面首屏加载目标：10 万条拦截记录时 < 300ms（本地基准，写进测试或基准脚本）。
- 旧数据：上线时把现有日志里的拦截记录一次性迁移进新表（幂等），迁移完不再回查日志表。

## R83 审查失败或结论无效被放行时，要醒目标记并入审计（2026-12-14，owner pY，并入 R67/R76/R82）

用户原话：「审查失败策略、无效结论策略默认放行，有没有记录到审计日志中心？」「怎么就不能有个醒目的放行并标记记录的字样」。

现状（origin/main plugins/tasks/request-filter/plugin.js:629-632）：审查失败（传输错误、超时、限流）或结论无效，且策略为放行时，代码直接 `return { action: "continue", findings }`。失败类型被丢掉，日志里只剩关键词命中，分不出是「模型判定放行」还是「审查失败被放行」。审计中心看不到。

验收：
- 每个触发了审查的请求都记录审查结果，分为以下几种：
  - 模型判定放行
  - 模型判定违规并拒绝
  - 审查失败（transport/timeout/rate_limit 等具体原因）后按策略放行或拒绝
  - 结论无效后按策略放行或拒绝
  - 仅关键词观察（observe）
- 「审查失败·已放行（已标记）」和「结论无效·已放行（已标记）」在以下位置用醒目的琥珀色或红色徽标显示：使用日志、审计中心拦截页、请求详情、审计总览计数。
- 这两种情况都有独立筛选。
- 这两种放行，以及 observe 放行，都写入 R82 的拦截表，带完整原始请求（证据规则同 R76），并产生审计事件。
- 测试覆盖每种结果的记录和徽标。审查超时时断言请求被放行，并且拦截表里有一行带完整原文的「审查失败·已放行」记录。

## R84 审查默认结合完整上下文（2026-12-14，owner pY，与 R66/#161 一起）

用户原话：「审查要结合上下文才能判断清楚，默认不得全部检查文本吗，怎么全部都选局部的」。

现状（origin/main plugins/tasks/request-filter/plugin.js:164-171）：审查触发范围默认 `user_text`，发送审查的文本默认 `last_user`。

验收：
- `reviewTrigger` 和 `reviewText` 的默认值都改为 `all_checked`（全部检查文本），带来源标签（system/user/assistant/tool）发给审查模型。
- 已安装但没有显式保存过这两项的实例，跟随新默认值；用户显式保存过的值保持不变。
- 上下文超过审查模型的输入上限时，按以下优先级保留：命中段落及其前后各一段、最近的消息、system 提示，其余截掉。截断这件事记进审查结果，在日志里可见（与 R83 的标记一起）。
- 测试：多轮对话里只有前面一轮含违规，最后一条用户消息无害，断言审查模型收到了完整上下文。

### R83 修订（用户 2026-12-14，以此为准）

用户原话：「关键词命中了就得标记该日志，并且同时保存进审计日志库。关键词命中了就是疑似违规；审查出来确定是了就是确定；审查不出来放行依旧是疑似违规。」

- **只要关键词命中，就是疑似违规。** 不管后续审查结果如何、请求是否放行，都要标记该条日志，并把完整原始请求写入审计库（R82 拦截表，证据规则同 R76）。
- 审计库里每条记录有一个判定状态：
  - 确认违规：审查模型判定违规
  - 疑似违规·审查失败（附具体原因）
  - 疑似违规·结论无效
  - 疑似违规·审查判定放行
  - 疑似违规·未审查（没开审查或 observe 模式）
- 是否放行是单独的一个字段，不改变判定状态。被放行的疑似违规，在日志、拦截页、详情、总览里都用醒目徽标标出「已放行·疑似违规」。
- 审计中心可以按判定状态和是否放行筛选，总览分别计数。
- 测试：
  - 关键词命中 + 审查超时 + 策略放行：断言请求放行，同时审计库有一条带完整原文的「疑似违规·审查失败（timeout）·已放行」记录。
  - 关键词命中 + 模型判定违规：断言为「确认违规」。

## R85 代理节点组：渠道选择节点组，按请求随机出口（2026-12-14，owner pR，排在 #102 之后）

用户原话：「是不是能添加节点、节点组，然后我直接能在渠道编辑页选择节点组，随机请求？」「不设置就默认请求从本机发起？」

现状：#102 和 12-10-proxy-management 只做了代理节点管理、Clash 导入（会解析 groups），以及账号选择单个代理。渠道仍然只有原来那个单一代理字符串，没有节点组，也不能随机。

验收：
- 代理页可以新建节点组：手动勾选节点，或者直接使用 Clash 导入的 group。一个节点可以属于多个组。
- 渠道编辑页的「出口」可选：不使用代理（默认，请求从处理该请求的本机直接发出，与现在一致）、单个节点、节点组。原来的代理字符串仍然兼容，作为「自定义」选项。
- 节点组的选择策略默认随机，每个请求单独选；可改为轮询。不健康的节点自动跳过（健康检查结果在代理页可见）。
- 全组都不可用时的行为可配置，默认直接报错（不偷偷改成直连暴露本机 IP），可以选择改为直连。
- 优先级：账号自己选的代理 > 渠道的节点或节点组 > 直连。
- 日志和请求详情记录本次实际使用的出口节点，敏感信息不出现在日志里。
- 多节点（R74）：每个实例都从自己这里连代理节点；节点组配置随快照下发，凭证不以明文下发。这一点和 p1N 对齐。
- 测试：节点组随机分布、坏节点跳过、全组不可用时报错和直连两种模式、未设置时直连与现有行为一致（回归）。三库 CI，渠道编辑 Playwright。

## R86 账号池渠道真正接入转发（2026-12-14，owner p1A，R77 的前置）

p1A 核实：#104 只合并了账号候选筛选，main 上账号池转发没有调用者。也就是说，把账号绑定进渠道之后，请求实际上不会经过绑定的账号转发。未提交的 WIP 在 `E:/MyNewProjects/Temp/new-api-account-pool-relay-integration-20261212`。

验收（沿用 12-10-account-pool-channel 的 R2–R5 和 Acceptance）：
- 账号池渠道的请求经过绑定账号转发：选择账号时遵守状态、过期时间、并发、优先级和冷却。
- 401 时刷新令牌后重试；429、额度用尽、鉴权错误时让该账号进入冷却，并切换到其他账号。
- 计费复用现有转发计费。日志记录实际使用的账号（R77 的基础）。
- Mock 上游跑通 Claude 和 Codex 的端到端测试。没有绑定账号的渠道行为不变（回归测试）。三库 CI，Playwright。
- 动手前完整读 .agents/rules/billing.md。

### R82 补充：审计记录要带完整的通用日志内容（用户 2026-12-14 20:30）

用户原话：「我看不见除了原始请求的记录。这个审计的记录除了独立以外，也要把通用日志这些记录一并（保存），要和通用日志的条目（一致）」。

- 拦截表的每一行，除了完整原始请求，还要保存这条请求在通用日志详情里的全部内容快照，包括：
  - 请求 ID、渠道、重试链路、令牌、分组、IP、处理节点和提交节点、响应时间和首字时间、路径、格式转换、每次尝试的时间线
  - 每个插件实例的阶段、耗时、审查模型、审查失败原因、规则、命中词
  - 请求模型和实际模型、输入/输出/缓存 token、计费模式、命中档位、单价、分组倍率、计费路径、总费用、分档价格表
- 写入时机：拦截发生时先写一行，填入请求侧字段；请求结束后，用同一个 request_id 把响应、尝试和计费字段补全。补全只追加字段，不改已写入的值，补全后的哈希也写入审计链。被拒绝的请求没有响应和计费部分，就写明「未发往上游」。
- 审计中心详情页复用通用日志详情组件来展示这份快照，再加上原始请求全文。通用日志被清空后，审计中心看到的内容不变。
- 表结构在这个 R82 PR 里一次定好（快照列用 JSON），以后不再为此做迁移。

### R84 补充：审查不能因为太长而失败

截图显示审查失败原因是 `too_long`（请求 45 万输入 token）。R84 默认送全部上下文后，这类失败只会更多。要求：送审文本永远按 R84 的优先级截断到审查模型的上限以内，`too_long` 不应再出现。截断这件事在审计记录里标明。测试：送 45 万 token 的请求，断言审查正常执行，没有出现 too_long。

### R82 补充二：列表范围和对齐（用户 2026-12-14 20:35）

用户原话：「对齐啊」「我要能整个列表看到所有经过请求处理插件处理过的」。

- 列表范围：凡是请求处理插件留下了处理记录的请求，全部进这张表、全部在列表里出现。包括命中、拒绝、放行并标记（observe）、改写、审查（各种结论）、审查失败和插件出错；不只是被拒绝的请求。
- 列表和通用日志列表对齐：相同的列（时间、用户、令牌、分组、模型、渠道、IP、耗时、token、费用、状态）、相同的排版和筛选习惯。在此基础上加插件列：实例、阶段、动作、判定状态（R83）、是否放行。
- 点开详情：同通用日志的详情抽屉，再加上原始请求全文和插件处理明细。
- 服务端分页，可以一直往后翻到最早的记录，不再有「扫描 5000 条」这类上限。

### R83 补充：审查模型的结果要完整可见（用户 2026-12-14 20:40）

用户原话：「我设置了审计模型，我要知道审计模型的结果」「这些我都要去哪看」。

- 每次审查都记录以下内容：
  - 审查模型
  - 结论（allowed/violates）和类别
  - 审查模型的原始输出全文
  - 实际送审的文本，以及截断标记（R84）
  - 审查耗时、审查调用的 token 和费用
  - 失败原因：timeout、canceled、too_long、rate_limit、invalid_verdict 等
  - 最终采用的策略（拒绝或放行）
- 查看位置：
  - 安全审计中心「拦截日志」页：列表加「审查结论」列；详情里有「审查模型结果」区块，显示以上全部内容。
  - 通用日志：条目带审查徽标，详情里同样有「审查模型结果」区块（R67）。
- 页面上方加一行说明，写清楚在哪里能看到什么，用户不用来问。

## R88 删除旧「审计日志」入口（2026-12-14，owner p1N，小改动）

用户原话：「移动合并进去，就把入口删掉」。

- **只在管理员侧删除**（用户补充：「管理员侧移除就好，用户侧还要显示」）：管理员看到的侧边栏和导航里，去掉旧「审计日志」入口和「已移至安全审计中心」的提示页。管理员访问旧地址时，直接跳转到安全审计中心对应的视图，不显示中间页。
- **普通用户侧保持不变**：普通用户仍然能看到自己的审计日志入口和页面，内容、权限、位置都和现在一样。测试要锁住这一点。
- 清理不再使用的组件和多语言文案。补 vitest，Playwright 断言侧边栏没有旧入口、旧地址会跳转。

## R89 审查调用自己被关键词规则拦下，失败后又按策略放行（2026-12-14，owner pY，最高优先级）

用户原话：「关键词命中，走站内模型审查，结果审查请求打进站内又命中关键词，然后我设置放行就直接放行了？」

已知：origin/main 的 `relay/requestplugin` 中，NewPlan 在 `common.IsSiteReview(ctx)` 时返回 nil，进程内的审查调用应当跳过插件。但用户线上看到的审查失败原因是 timeout、canceled、too_long，且部署是多节点（处理节点 newapi-node-us01）。

验收：
- 用用户的真实配置复现，看清审查调用实际走的路径：审查端点是站内相对路径还是完整域名；在多节点下，审查请求是否被转到了另一个节点，并在那里被当成普通请求跑了插件。
- 任何路径下，审查调用都不能再经过请求处理插件。标记要用服务端内部签名，不能用客户端能伪造的普通请求头，外部请求带上这个标记一律剥掉。
- 审查调用失败不能被悄悄放行：按 R83 标记为「疑似违规·审查失败」，并完整记录。
- 端到端测试：请求带关键词 → 审查调用 → 断言审查请求没有被插件拦截、审查正常给出结论。多节点场景也要覆盖。

### R89 修订（用户 2026-12-14 21:00：单节点，审查端点只能选 /v1/chat/completions）

- 用户截图里的两条插件记录，不是「审查请求自己又命中关键词」，而是同一个请求在两个阶段各检查了一次：「读取请求前」（ingress）和「最终检查」。两次都命中 hax0r、两次都送审，两次都因为请求有 45 万 token 而以 too_long 失败，最后按放行策略放行了。
- 进程内的审查调用确实会跳过插件（plan.go 的 NewPlan 在 IsSiteReview 时返回 nil，2026-12-12 起就有）。R89 保留一条回归测试锁住这一点，不再做多节点排查。
- R89 新的范围：
  - 同一请求如果送审文本没变，只审查一次，后面的阶段直接复用第一次的结论；文本被改写过才重审。两次审查都要在记录里写明。
  - too_long 由 R84 的截断解决。
  - 失败后放行一律按 R83 标记为「疑似违规·审查失败·已放行」。

## R90 改违禁词、关审查不要二步验证；正常操作不该触发「请求过多」（2026-12-14，owner pJ，高优先级）

用户原话：「我违禁词修改、关闭模型审查，为什么还要二步安全验证？」「为什么我还会请求过于频繁？请求过多，请在 213 秒后重试」。

现状：`/api/verify` 同时挂了 `CriticalRateLimit()`（按 IP）和 `UserCriticalRateLimit("security-verification")`，默认 20 次/20 分钟（CRITICAL_RATE_LIMIT、CRITICAL_RATE_LIMIT_DURATION）。step-up 证明是一次性的，每次保存都要重新验证，管理员连续改几次设置就会被限流。

验收：
- 修改请求处理插件配置（违禁词、规则、开关模型审查、审查模型、策略、提示词）不再需要二步验证，root/管理员登录状态即可保存。改动照常写审计事件（R83/安全审计中心），记录改了什么。
- 仍然需要二步验证的操作，列一张清单发给 pN 确认：清空审计、开启审计新链段、导出密钥类数据、删除证据、修改管理员账号安全设置等。清单以外的设置都不要求二步验证。
- 二步验证通过后，同一会话 10 分钟内的其他敏感操作不用重复验证（可配置），不再每次保存都验一遍。
- 限流只防暴力破解：只有验证**失败**才计入限流；验证成功和普通设置保存不计数。页面不能因为正常操作出现「请求过多」。
- 测试：
  - 连续保存插件配置 30 次，全部成功，没有二步验证、没有 429。
  - 连续输错验证码会被限流。
  - 验证成功后 10 分钟内再执行清单内的操作，不再要求验证。

## R91 数据库连接池默认值适配小机器（2026-12-14，owner p1S，R69 之后的独立小 PR）

依据：E:/MyNewProjects/Temp/new-api-reset-20261212/prod-cpu-diagnosis-20261214.md。默认值 MaxOpen 1000、MaxIdle 100、Lifetime 60s（model/main.go:213-215 和 273-275，主库和日志库两处都是）。

验收：
- 默认值按机器规格计算：读 cgroup 限额和宿主机资源，取较小的那个；读不到时保守回退。2 核 2G 的起点是每个实例单池 MaxOpen 20、MaxIdle 8、Lifetime 1800 秒。主库和独立日志库合计算进总预算。
- 显式设置的 SQL_MAX_*（包括 0）原样生效，不被覆盖。
- 文档讲清楚：多实例时的连接预算、和代理超时的关系。
- 验证指标：DB.Stats 的 WaitCount、WaitDuration，MaxLifetimeClosed 增量，PG 新建连接的速率，换页量。三库 CI。
- 注意：这一项解决不了整机换页。整机换页靠用户停掉同机多余的服务。

### R90 二步验证清单（pN 2026-12-14 23:00 确认）

总原则：会泄露密钥、销毁证据、改变登录凭据或权限的操作保留二步验证；日常写操作一律不要。验证成功后 10 分钟内不重复验证，所有操作照常写审计。

保留二步验证：
- 审计：清空、导出、保留期变更、开启新链段、删除证据
- 渠道密钥：查看明文、导出
- 管理访问令牌：创建、修改授权、撤销；令牌自定义密钥和轮换
- 本人账号安全：设置或修改密码、增删通行密钥、绑定解绑、二步验证和恢复码、关闭登录验证、注销账号
- 管理用户：删除、角色变更、重置认证、恢复已删除用户
- 账号凭证：查看或导出明文凭证、删除凭证
- CPA：修改管理密钥

取消二步验证（从现有 scope 中移出）：
- 所有请求处理插件的配置保存
- 管理用户的新建、普通编辑（额度、分组、备注等）、启用和禁用
- 账号凭证的导入、新增、不显示明文的编辑、测试和探测、刷新用量
- CPA 凭证的探测、导入、启停
- 替换渠道密钥或账号凭证的真实密钥：只写入、不回显旧值，不需要二步验证，照常写审计

## R92 usage_events 无限增长（2026-12-14，owner p1S，R91 之后）

生产实测（2026-12-14 23:20）：new-api 库共 3.2 GB。各表大小：
- logs：1228 MB
- **usage_events：940 MB**
- audit_logs：252 MB
- log_request_manifests、blobs、chunk_refs、details：合计约 490 MB
- **usage_legacy_acknowledgements：130 MB**

origin/main 里没有找到 usage_events 的保留或清理逻辑。

验收：
- 说清楚 usage_events 和 usage_legacy_acknowledgements 存的是什么、被谁读取、能不能汇总。
- 给出保留策略：明细保留 N 天（可配置）；过期的明细汇总成按小时或按天的聚合，统计页结果不变。清理分批进行，不长时间锁表。
- legacy acknowledgement 如果已经没用了，给出安全的清理路径。
- 管理后台显示各大表的占用和保留设置。
- 动计费相关代码前，先完整读 .agents/rules/billing.md。三库 CI。

## Part C 拆分（2026-12-15，owner p1N，pN 已批准）

按顺序拆成 3 个 PR，需求依据 12-12-security-audit/prd.md:53-85。

1. **C2 异步复审**
   - 复用：audit_review_scheduler、budget、R10 会话游标、C1 插件配置。按时间窗做异步复审，结果进拦截日志。
   - 验收：
     - CPU 超过阈值立即暂停，降下来后接着审。
     - 租约切换、重试都不会重复记账。
     - 采样和分组队列生效。
     - 超大上下文先做摘要并限长，工具结果和媒体内容裁掉。
     - 命中的证据按 R76 规则复制进审计库，来源日志清空后仍然能查。
2. **C3 疑似分和自动封禁**
   - 复用 C2 的结论和用户状态，在时间窗内累计疑似分。只有确认违规才计入自动封禁阈值。自动封禁默认关闭。
   - 验收：边界、幂等、通知、审计都覆盖；只有 root 能解封，且需要一次性二步验证；封禁和解封跨节点生效。
3. **C4 预哈希名单**
   - 复用 R10 的消息哈希、插件的同步入口、审计中心列表。
   - 只有本身就构成违规、并且达到最短长度，或者 root 明确确认过的内容，才进全局名单。上下文里的命中只记到会话和疑似分；「继续」这类消息永远不会被全局拦截。
   - 验收：
     - 同样的内容再次出现时直接拦截，不调用 AI。
     - 单条删除和清空都要二步验证，并写审计。
     - 名单变动跨节点生效。

每个 PR 都要跑定向回归、三库 CI、相关的 Vitest 和 Playwright。和 pY 的证据表、插件记录对接；普通请求不另存副本。

## R93 安全审计读出全部数据，审计链不受日志库类型限制（2026-12-15，owner wAC:p3，基于 R82 分支）

用户原话：「不是验证不验证的。。。这些日志本来存在的时间就比安全审计前啊。。」「不应该在代码层面弄成这样啊 数据要全部做好读取啊」。

现状：审计中心显示「审计链 Not supported，已验证行数 0/0，代次 0」。audit_logs 和审计链在 LOG_DB；日志库为 ClickHouse、LOG_DB 不可用、缺 chain_hash 列或验证查询出错时，model/audit_chain.go:630-635 和 model/security_audit.go:1070-1076 全部归零成「不支持」。

验收：
- 审计表、审计链检查点、R76 证据、R82 拦截表统一放主库，与 LOG_DB 类型无关；ClickHouse 日志库下审计链照常验证。
- 上线前就存在的数据全部读进审计中心：LOG_DB 里已有的 audit_logs 行（含 ClickHouse）、R82 回填的历史拦截记录及其当时可取到的完整通用日志条目和原始请求，一次性幂等导入主库，并纳入审计链，标明「历史导入」和导入时间。导入后不再回查 LOG_DB。
- 链状态只显示真实原因：已验证 / 历史导入段 / 密钥更换（R75）/ 查询失败 / 结构不完整 / 链断裂。有数据时不再出现 0/0 或 Not supported。
- 测试：ClickHouse 日志库 + 已有历史审计行和拦截日志的库升级后，审计中心列出全部历史行，链为已验证；清空 LOG_DB 日志表后审计内容不变；启动迁移连跑两次幂等。三库 CI。

## 2026-12-15 派工（pN 在 wAC:p25 派给同工作区 Pi）

- wAC:p2：R82+R76 收尾（R76 未提交的前端并进 R82 分支，Playwright），工作区 new-api-r82-interceptions-20261214。
- wAC:p3：R93，工作区 new-api-r93-audit-primary-20261215（分支 feat/audit-primary-store-20261215，基于 R82 head ab489451c）。
- wAC:p4：异常行为 tab 加载慢，工作区 new-api-anomaly-tab-perf-20261215（分支 perf/audit-anomaly-tab-20261215，基于 main 4378a54a2）。
- wAC:p5：#167（R75）CI 红：run 49442404186 的 DB integration 1/6 与 Relay policy/request logs/database integration 两个失败 job，工作区 new-api-r75-audit-segment-20261214。
- 任务书：E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/dispatch-20261215-audit.md

## R94 CPU 队列活锁：大请求全站 429「CPU queue wait timed out」（2026-12-15，最高优先级，交付为 #170，修复 wAC:p29，审查 wAC:p28；计划见子任务 12-15-pr-backlog-merge）

用户贴出根因（已对照代码核实）：#159（67b6f17bd，R68，owner p1A）把本地 CPU 准入槽位占满整个上游响应。
- `middleware/cpu_queue.go:176-177` 放行后 `defer q.complete(...)` 再 `c.Next()`，30–300 秒的上游流式 I/O 全程占槽。
- `:58` limit 初始 1；`:188-190` 处理超过 5 秒就把 limit 减半并清零 healthy，长请求让 limit 永远停在 1。
- `:98-100` draining 只在 waiting 为空且 active==0 时复位；CPU 回落到 1% 后，只要持续有 ≥256KiB 请求，大请求被永久串行，后面的等满 60 秒报 429。
- `:111`、`:171` Retry-After 写死 1，客户端 1 秒后重进队尾，维持 waiting>0。

验收：
- 准入槽只覆盖本地 CPU 阶段（读正文、解析、计 token、格式转换），发往上游之前释放；上游等待和流式输出不占槽、不计入慢请求判定。
- limit 初始值和增长按 CPU 核数等实际容量，不从 1 起步；CPU 回落到阈值以下时立即退出 draining 并放行等待队列，不要求队列先清空。
- Retry-After 按队列估算并加抖动，不写死 1。
- 回归测试（先红后绿）：上游 60 秒长流式在 CPU 正常时不降低 limit；过载解除后持续有大请求进入，队列能排空且不出现 429；CPU 低时大请求不排队；Retry-After 不为 1。保留 R68 的开关和原有测试。

## R95 管理员操作不限流、正常点击不限流、登录只限失败尝试；R96 并发/队列/性能统一检查（2026-12-15，tab5：p2G 限流、p2H 并发、p2J 队列、p2K 性能）

详见子任务 `.trellis/tasks/12-15-logic-audit/prd.md`。

## R97 管理员等级与权限预设（2026-12-15，用户已确认按表格执行；tab6：p2M 后端、p2N 前端，工作区 new-api-admin-roles-20261215）

方案见子任务 `.trellis/tasks/12-15-admin-roles/prd.md`：L0 Root、L1 高级管理员、L2 渠道运维、L3 客服、L4 审计员，权限开箱即用。

## R98 一个渠道：任意客户端格式到任意上游端点（含 Gemini 专用端点，按模型/Key/渠道声明）（2026-12-15，tab7：p2Q 后端、p2R 前端，工作区 new-api-any-endpoint-20261215）

详见子任务 `.trellis/tasks/12-15-any-endpoint-routing/prd.md`。

## R99 线上幽灵并发紧急热修（2026-12-17，Team 5/6 对齐）

工作区 `E:/MyNewProjects/Temp/new-api-fix-ghost-concurrency-20261217`，分支 `fix/ghost-channel-concurrency-20261217`。要求按五层分别审计并发/窗口限流、渠道池、Key池、Key分组池、多节点 Redis ZSET；追踪 100+ 计数对应的真实 owner、续租、释放、读数/UI 全因果链。Responses WebSocket 空闲连接可保持协议 socket，但必须在每轮结束时释放渠道/Key/池 lease；下一轮只对原固定 allocation 重新 Acquire，终端结算/错误/取消/panic 都恰好释放。`releaseUnlimited` 必须移除所有 owner alias、marker 和节点索引；异步失败清理 owner-specific 且有上界。新租约按 `NODE_NAME + boot_id` 建节点/boot Redis owner 索引，启动先原子 claim 新 boot、fence 旧 boot、仅清理该 NODE_NAME 下旧 boot 的渠道/Key/池占位，绝不清在线其他节点；续租使用 Redis TIME 与 boot fence，硬退出依 30 秒 lease TTL 回收。存量无归属旧格式不可按节点安全识别时不准全局清 ZSET，保留 TTL 回收并如实记录兼容边界。Redis读取/准入按 server TIME 清理过期 owner；限流窗口不得与并发计数合并。当前分支没有 `concurrency_groups` / named-group admission API；索引协议支持 pool identity，但 Team 6 必须在真实组池实现路径接入，报告不可伪称本分支已覆盖已不存在的组代码。

验收由 `.trellis/tasks/12-17-ghost-channel-concurrency/prd.md` 定义：最少 101 owner 的真实 Redis 回归、同节点重启精准清除、不误删其他 node/boot 活跃成员、延迟旧 heartbeat/release 不复活或误清 successor、正常结束即时归零、硬退出不超过30秒、空闲 WS 仍保持 client socket 但活跃 lease 为0、第二轮重新 Acquire 并结束归零。用户要求本工作树仅写代码/配套测试，无 push/commit；本地只做 `git status` 和 `git diff --check`，禁止 verify/vitest/rsbuild/go test/全量 build。完成后写 external `handoff-20261217-ghost-concurrency.md`（末行 `STATUS: DONE`）交 Codex Review。

### R82/R83 补充三（用户 2026-12-15）：命中即入审计、通用日志标注已处理、条目说清楚

用户原话：「我都说了违禁词 触发了就直接写入审计中心 同时在通用日志页要明确标注已处理」「审计中心 拦截日志 异常行为加载还是巨卡巨慢啊」「然后显示出来的条目信息也不明确啊」。

- 违禁词（及任何请求处理插件规则）一命中，就在判定当时同步写入审计中心的拦截表，带完整原始请求和通用日志快照；不等审查模型、不等请求结束、不靠后台补扫。
- 通用日志页：被插件处理过的条目在列表里有醒目标签，写明处理结果（已拦截 / 已放行并标记 / 已改写 / 审查失败已放行），点开详情能跳到审计中心对应记录。
- 审计中心的拦截日志和异常行为：每一行一眼能看懂——时间、用户、令牌、模型、命中的规则或关键词、处理结果、原因；异常行为写明是什么异常、涉及谁、多少次、时间范围，并能点到相关请求。不出现只有内部代码或空白字段的条目。
- 两个页面首屏 < 300ms（10 万条记录基准），服务端分页。
- 用户补充（2026-12-15）：「还有处理详情」「关键词是触发哪个关键词」。通用日志详情和审计中心详情都要有「处理详情」区块：按顺序列出每个插件实例的阶段、动作、命中的规则、**命中的具体关键词**（原词，以及它在请求里出现的位置和前后一小段原文）、审查模型及其结论和理由、耗时、最终处理结果。列表里也直接显示命中的关键词。
- 用户补充（2026-12-15）：「还有自动刷新我要5s 10s 30s 这样的 1分钟是要干什么」。通用日志和审计中心各列表的自动刷新选项改为 关闭 / 5 秒 / 10 秒 / 30 秒（共享组件，wAC:p2V；审计中心页面由 p2、p4 接入）。

## 2026-12-15 全量派工（用户：「所有任务没做的待做的全部派给pi去做啊 不要有排队等待的啊」）

任务书：`E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/dispatch-20261215-sweep.md`。
- tab9：p2W R78 凭证管理页 UI；p2X R86 账号池接入转发；p2Y R77+R52 账号用量与日志显示账号；p2Z R79 对齐 sub2api；p20 R84+R89 审查上下文与递归；p31 #102+R85 代理节点。
- tab10：p32 R91+R92 连接池与 usage_events；p33 R69 预扣款；p34 R80 Key 编辑弹窗；p35 R71 密钥轮换；p36 R67 通用日志处理标签与处理详情；p37 R1–R66 早期需求核查与补齐。
- 分工调整：#102 从 p29 移给 p31；通用日志的处理标签/关键词/处理详情从 p2 移给 p36，p2 专注拦截表与审计中心拦截日志页。

## 2026-12-16 用户规则更新：Pi 模型

- 所有 workspace 的 Pi 统一使用 `newapi/deepseek-v4.1-flash-1214`，thinking `max`；新会话及 `/new` 恢复会话均使用该模型，禁止自动切回 GPT。
- Pi 自动重试上限为 20 次。断流、429、连接中断或超过 100 轮时保留任务/worktree，按此模型重开并完整重派。
- 本次盘点 30 个 workspace 中的 85 个 Pi；将 24 个仍用 GPT 的 pane 切换到 DeepSeek，含工作中的 `wAC:p2B`。修改本机 Pi 默认模型和 max thinking 配置，并同步更新用户级 AGENTS 与 `pi-rules.md`。

## 2026-12-16 协调与验收

- wAC:p38 负责合入和发布，p3B 负责异常结束后的恢复。逐项派单见 notes/dispatch-20261216-p38.md。以工具结果、实际差异、PR 最新提交的 CI 和镜像记录分别核对开工、交付、合并和发布。
- 核查同域四条 A 记录下固定密钥仍掉线的原因。区分短暂心跳或存储故障与真实撤销。保留 SQL、Redis 和 WireGuard 直连，独立的主节点 HTTPS 地址仅用于回落。每次心跳读取手填公网 IP，独立于 DNS 轮换。
- 主页保留资源读数，独立控制三个阈值。API 信息固定高度滚动，支持多实例绑定与逐域名复制和跳转。用量概览四卡只保留“全站”。
- 修复违禁词试运行，保持无模型调用、无费用。套餐改动由管理员显式应用，默认保留已用额度。支持注册邀请码和额度兑换码自定义前缀，明确注册和兑换失败原因。
- 模型路由支持 Key 优先级和同档随机，保留粘性。基本身份验证仅密码登录默认开启，保留已保存设置。核对 OAuth 设置合并。

## Team 8 worktree reconciliation — 2026-12-17

工作目录 `E:/MyNewProjects/Temp/new-api-feat-t8-ops-cpu-logs-20261217`、分支 `feat/t8-ops-batch-cpu-rawlogs-20261217`，按用户指定基线 `origin/main=8c72298c4` 核对 `.trellis/tasks/11-11-gateway-ops-batch/`、`.trellis/tasks/12-08-long-context-cpu/`、`.trellis/tasks/12-05-raw-request-log-capacity/`，并验证 #113/#115/#116/#118/#160/#170 的集成 ancestry、final-head Actions 和 Docker release 分别记录。不要重做 R69 或其他组已领任务。

- 已确认 R1–R9 产品源自 `b23bc566b1caa09863b328de6b1420bfcd565b00`，是 `8c72298c4` 的祖先；按 `11-11-gateway-ops-batch/reports/FINAL.md` 标注测试/部署未验证项，不把源码合入等同于上线验收。
- 专项缺口：long-context raw logging 的 final #118 hosted 五样本基准仍比其相同 fixture baseline 慢且分配更多；需检查最小真实热路径并添加针对性回归/优化，性能接受以之后相同 fixture Actions 为准。生产 10 分钟 CPU profile 与同流量部署后对照未测，不能宣称 CPU 目标已达成。
- Source reconciliation：R1–R9 主功能源在祖先 `b23bc566b1caa09863b328de6b1420bfcd565b00`；R2 AC2.4 的实际 Redis gate 和 R7 的 MySQL/PostgreSQL/ClickHouse 匹配分支仍需该工作树后续 hosted run 才接受。R4 `AzureKiln` 网关实际支持 userinfo `picture` 与 OIDC ID Token `picture`，但 new-api OIDC 的 OAuth provider 只读 userinfo，ID-token-only picture 仍是明确差距；R5 组件单测已报告，真实窄屏浏览器验收未做。R6 的 #118 DB3 实际分支通过覆盖 SQLite/MySQL/PostgreSQL/ClickHouse 缓存语义，但大表/整请求性能仍未测；R9 AC9.2 的 #118 DB4 实际 SQLite/MySQL/PostgreSQL 邀请并发分支通过， supersedes `FINAL.md` 的旧 SQLite-only 记录。详见同目录 `11-11-gateway-ops-batch/reports/FINAL.md` Team 8 reconciliation。
- CPU acceptance：#113 diagnostics source/CI/release 已记录，但现场 10 分钟采样未做；R7/R8 热路径属于 p1S，不在本 worker 的源修改范围。#115 shared scanner/filter source 已合并；#118 raw storage source/functional CI 已合并但同 fixture 的 final five-sample benchmark 明确回退（Capture 2.079x、Pipeline 3.021x、Read 2.347x），因此不能宣称 raw-log CPU 优化完成；#170 是 CPU admission queue 429/livelock 修复，不是网关总 CPU/吞吐验收。
- 本轮允许的工作是上述窄范围修复、对应测试和 handoff；禁止无路径 rg/fd 扫盘、全量本地构建/测试、push/release 或改写其他组所有权文件。交接分别标记 `HANDOFF_NEEDED` / `DONE`，后者只表示本审查源码/报告工作已交齐，不代表生产验收完成。

## R99 — 手动全渠道并发校准是安全兜底（2026-12-17；child `12-17-channel-concurrency-refresh`）

用户要求：并发读数必须精准；手动刷新仅作兜底，必须与 Team 5 `p3W` 的重启归属协议使用同一 `node_name + boot_id` 证据和既有 owner 字符串，禁止新造租约/Redis owner 写路径。Team 6 p42 正扩展 `controller/channel_concurrency.go` 的渠道/Key/组读数投影，本交付复用该 GET 投影，不改写或重复实现。

- 管理员点击渠道工具栏“刷新并发数”时，服务端按同一共享 reconciler 全站校准：仅使用 Redis 服务端时间清理过期 owner，或按权威归属索引移除已证实 superseded/offline boot 的精确 ZSET 成员；健康节点、其渠道/Key/组租约和无限计数 owner 必须保留。节点名缺项、一次心跳过期、Redis/索引读取错误不得被当作死亡证明；任何读数未知都不能回报成功零。
- 复用 p3W 已确认的 owner/member/index 及 startup-fence 语义；启动清理、手动刷新、续租、释放不得分叉。保留现有 `GET /api/channel/concurrency`、200-ID 约束和每个 owner 的精确删除语义。
- 全站重算必须能覆盖 201+ 渠道：后端 owner 索引清理有界分批；前端只对当前展示页按现有 200-ID GET 合约分批刷新，并同步已打开渠道详情、Key/组与模型路由读数。页面切换、会话切换、连续点击和迟到响应不得覆盖新读数。
- 新 POST 运维操作使用 `ChannelOperate` 服务器授权和同等 UI 权限，覆盖匿名、普通用户、只读管理员、获授权运维管理员和 root；现有 GET 仍是 `ChannelRead`。不得扩大 PAT 权限或返回 owner/node/凭据等敏感信息。
- 加入具体后端回归、Vitest、真实 Playwright。断言涵盖 201+ 渠道、健康节点保留、过期精确删除、错误/unknown、权限矩阵、刷新与并发读取竞态、详情及多密钥刷新。七种 locale 全覆盖，不改 `web/scripts/add-missing-keys.mjs`。
- P3W 的 node-scoped restart-purge、空闲 WebSocket 单轮释放和 `releaseUnlimited` 清理由 Team 5 负责；本子任务只消费同一服务 reconciler，并记录其联审依赖，不替代该验收。

## 2026-12-20 多密钥管理和模型路由

- #228 修复优先级全为零时拖动后顺序不保存的问题。拖到同档中间保留同档，跨档没有整数空位时只移动必要的连续档，其余 Key 保持相对顺序和权重。顺序和优先级须原子保存。
- 用户补充要求在具体分组和全部分组提供「应用到全局」。确认后以当前组的 Key 相对顺序、优先级、权重更新同一模型的共享配置，其他 Key 保留原全局设置。各组继续按权限过滤，独立编辑和重置仍可用。确认期间任一目标变动均拒绝过期操作。
- #229 编辑并发组只列组内成员，通过添加现有密钥选择渠道内其他密钥。新建组直接选择。多密钥管理按并发组和状态组合筛选，支持未分组。
- #229 批量编辑按当前筛选结果逐行修改名称、备注、密钥、并发组。密钥留空保留原值，逐条校验版本，部分失败提示已保存数量。模型独立管理。
- #229 批量从上游拉取模型支持覆盖和追加，界面默认覆盖。各密钥仅应用自身勾选的模型，未选或拉取失败的密钥保持原样。

## 2026-12-20 站内模型审查

- 排查跨渠道的审查 500 和非流式调用。正式审查和插件「试一试」共用流式请求，收齐完整结论再判定。上游返回普通 Chat JSON 时就地解析，维持一次派发和既有输出限额，不改变普通请求。
- 审查错误日志向管理员展示有界的失败类别，不记录审查原文、响应正文或凭据。生产样本未保留响应体，现有日志不足以认定所有失败来自同一原因。

## 2026-12-22 凭证页、出口页、CPA 用量、探测状态与侧边栏图标

任务书在 `E:\MyNewProjects\Temp\new-api-key-routing-notes-20261206\brief-*-20261222.md`，交接为同目录 `handoff-*-20261222.md`。

- 出口探测（p3F，`fix/egress-probe-state-20261222`）：渠道变动后不再误判失败，本机不再变未知，连续 3 次失败才翻转，失败原因细分，最近结果跨实例保存。
- 二次验证：设置实例域名、测试出口、新建和编辑分组、代理测试、同步不再要求；创建/删除/导入/导出/部署等仍要求。
- 「IP / 出口」页（p5D，`feat/egress-page-redesign-20261222`）：与其他页面统一，顺序同系统信息页，默认隐藏失效实例并可切换，每 10 秒自动更新，域名可行内编辑、清空、批量编辑。
- 侧边栏图标（p59，`fix/sidebar-unique-icons-20261222`）：所有条目图标互不相同。
- CPA 用量（p5B，`feat/cpa-usage-snapshots-20261222`）：用量落库，网页刷新后仍显示，每 30 分钟自动刷新，补 Kimi、Grok、Antigravity；本地账号批量编辑接口。
- 凭证管理页（p5C，`feat/accounts-page-redesign-20261222`）：列表和卡片重做，加批量编辑，保留全部旧功能，同时完成 R78 未完成项。
- main 定时 CI 的 `TestChannelWaitPoolGrantLostReplyRetriesExactCleanup` 数据竞争（p58，`fix/channel-wait-test-race-20261222`）。
- 模型路由优先级（`fix/route-priority-ranking-20261222`）：全 0 列表里拖到同档中间时拆开该档，优先级随拖动变化；加「一键排序」，按当前顺序从 N 编到 1（数字越大越先用），可撤销。从别的档拖入仍按 #228 加入该档。
- 线上故障 `node_egress_unavailable`（p3F，egress-probe 任务书追加 A–F，单独先发）：转发一致性只比较本次请求相关的渠道与出口配置，无关渠道变动不得影响转发；认证和单跳限制不放宽；节点不可用时仍失败，不走本机。
- 绑定节点覆盖全部上游请求（p40，`feat/egress-node-coverage-20261222`）：拉模型、余额、Codex 用量、换令牌、AWS、Coze、Dify、Replicate、百度、Vertex、Midjourney、任务插件、视频下载、WebSocket。渠道代理同样覆盖；测试的全部入口都算；加防漏测试，新增渠道请求没走统一入口时 CI 失败。
- 渠道表单的出口节点放在代理设置上面（p59）。
- 审查、PR、CI、合并、发布由 Codex wAC:p5E 负责，任务书 `brief-codex-root-20261222.md`。
- 多密钥渠道测试（p4X，`fix/channel-test-key-selection-20261222`）：不指定密钥时也能选中配置了该模型的密钥；上游拒绝记录不再永久拦截测试，成功即清除；没有可用密钥时写明具体原因和密钥。
- 指纹库（p4W，`feat/fingerprint-bank-update-20261222`）：指纹页一键更新到官方库，校验后切换，多实例同步，可切回内置库。

## 2026-12-23 看板权限、密钥页范围与未保存渠道

- 普通用户看不到数据看板（#250 已合并，`e50938b75`）：`/api/data/self`、`/api/data/flow/self` 对登录用户开放，全站数据接口仍限管理员。
- 管理员 API 密钥页（p3F，`fix/own-api-keys-default-20261223`）：默认只显示自己的密钥，不再直接列出全站密钥；搜索接口补上与列表相同的令牌权限检查。
- 凭证页与 CPA 用量（p4X，PR #249）：单行刷新失败按真实原因处理，不一律停用来源；统计数字覆盖全部凭证，不只当前页。
- 未保存的渠道绑定节点后获取模型（p5B，`feat/egress-entrytests-channels-20261223`）：节点设置未保存或与已保存的不同，提示先保存且不发请求；直连渠道和表单代理的行为不变。
- 日夜切换：登录后的页面和公开页可切换。登录页没有切换按钮，是否添加由用户决定。

## 2026-12-24 日志总容量与凭证账号格

- 全部日志总容量上限（p59，`feat/log-total-capacity-20261224`）：「日志维护」加一个 GB 输入框，合计 9 张日志表，超过后滚动清理最旧内容；统计、额度、账单不变，审计证据不删。任务书 `brief-log-total-capacity-20261222.md`。
- 凭证页账号格（p4X，PR #249）：邮箱只出现一次，平台用图标，文件名移到详情，来源只显示一次。
- 指纹参考库（p4W，`fix/fingerprint-bank-ui-20261224`）：页头只留来源按钮和更新按钮，详情进弹层；更新在服务端后台执行，弹窗立即关闭。
- 全站界面排查（p5C）：只出问题清单和截图，不改代码。
- mihomo 集群引擎（p4Z，`fix/mihomo-engine-20261224`，紧急）：修启动配置错误，用真实 mihomo 测试；启用改为后台执行，逐台显示进度和失败原因；弹窗分页，默认隐藏失联实例。
- 订阅导入（p4K，`feat/subscription-nodes-20261224`）：YAML 分组生成出口分组，导入后可全部启用，批量启停，按名称自然排序并可切换，节点状态按实例真实上报显示。

## 2026-12-24: credentials and proxies page redesign

- Credentials and proxies are designed as whole pages; screenshots at 1440 and 390 px are reviewed before merge.
- Row actions match the API keys page: one horizontal row of icon buttons with tooltips, never mixed with text buttons.
- Egress status uses the heartbeat first, then the instance domain. "Not checked" is no longer shown; offline nodes are hidden by default.
- The egress tab scrolls. The master instance sorts first in the instance list and the egress tab.
- Neither page asks for second verification, except when clear passwords or tokens are shown or exported. The user requested this. Root session, audit and revision checks stay.
- Subscriptions support front and landing nodes through `dialer-proxy`, proxy groups, and proxy providers. A failed front node must not fall back to a direct connection.

## 2026-12-24: channel check-in and row actions

- Site accounts for check-in are managed on the credentials page. It imports the file exported by `azurekiln-gateway-checkin`, updates duplicates, and binds matching channels automatically (`feat/checkin-accounts-20261224`).
- Expired site sessions renew with the refresh token or a password login, through the channel's egress policy.
- Release condition: import, bind, check and check in work end to end, with screenshots reviewed at 1440 and 390 px.
- Follow-up (`feat/checkin-schedule-20261224`): edit the daily time, time zone and random delay; pause; sign in again with a verification code; bind an account without second verification. Notifications are not included.
- Other pages with mixed icon and text row actions use the same horizontal icon row (`fix/row-actions-20261224`).

## 2026-12-28：对账结果、当天新需求与分工

协调方式（用户当天明确）：root 只派单、审查、跟 CI、合并、发布和汇报，不写代码；两个标签页各 4 个 `kimi-k3 max` 的 Pi（pi-A：p5P p5R p5S p5T；pi-B：p5Q p5V p5W p5X）。进度用表格加百分比回答：代码写完 60%，本地测试过 75%，CI 全绿 90%，发布上线 100%。

### 当天新需求

- 数据看板的「已记录」字样删除（#259，已上线 `custom-20261227-78b329b`）。
- root 在用户列表里自己那一行要能编辑（#262，已合并 `869ff7ad0`，等安装包发布）。
- 发布流程：GitHub 分不到 macOS 机器时，约 15 分钟后整个 run 按「已取消」处理，后面的桌面安装包和发布 job 全部被跳过（run 52241357730、52273593519），#264 放宽条件没有用。macOS 移到单独的 `fork-release-macos.yaml`，由发布成功后触发补传；Linux/Windows 发布不再等它（p5Q，#265，已合并 `02c97bb26`，发布 run 52289371047）。
- 安全修复：订阅管理的 5 个写接口没有做角色等级检查，普通管理员能改 root 和同级管理员的订阅；`AdminDisable2FA`、`AdminResetPasskey` 一并核对（p5X，`fix/subscription-admin-hierarchy-20261228`，随 #260 合并）。ASVS 4.0.3 V4.1.1、V4.1.5、V7.1.2。

### R8–R99 对账结论（报告在 `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/reports-20261228/`）

没做或只做了一半的，全部已派人：

| 编号 | 缺什么 | 负责 | 分支 |
|---|---|---|---|
| R13 | 手机宽度下模型路由页弹层是否重叠没有断言 | p5T（R53 之后） | — |
| R24 | 渠道选择器优化前后的实测倍数报告 | p5T（R53 之后） | — |
| R51 | 多密钥渠道按并发组查余额；初版把旧分组金额算进总额、失败时掉总额，返工中 | p5S | `feat/multi-key-balance-20261228` |
| R53 | 清日志确认框没说明哪些统计会重算 | p5T | `fix/step-up-trim-20261228` |
| R60 | 并发只显示数字，状态用颜色 | p5Q（已写完） | `fix/channel-concurrency-number-20261228` |
| R61 | 渠道详情每个模型的 5 个状态小条，按本渠道每次尝试统计 | p5V | `feat/channel-model-health-bars-20261228` |
| R67 | 见原条目 | p5Q（发布拆分之后） | — |
| R68 | CPU 过载时并发上限随负载自动升降的证据和面板 | p5S（R51 之后，先出方案） | `feat/cpu-adaptive-limit-20261228` |
| R69 | 预扣 400 刀：真因已找到，见下 | p5W | `fix/reservation-cap-20261228` |
| R71 | 一键重加密、密钥状态页 | p5W（R69 之后） | — |
| R74 | 边缘节点模式没有接进主程序，见下；另缺 worker 部署文件和加减节点步骤 | p5V（R61 之后，先出方案） | — |
| R77、R52 | 按账号统计用量、日志显示账号，依赖 R86 | p5X（R86 之后） | — |
| R79 | 重新授权、定时测试、Spark 影子账号、隐私设置 | R86 之后 | — |
| R83、R89 | 审计中心拦截列表显示审查判定和是否放行，可筛选 | p5R | `feat/interception-verdict-20261228` |
| R85 | 渠道出口选不了代理节点和订阅分组，见下 | p5P（#253 之后） | `feat/channel-proxy-nodes-20261228` |
| R86 | 账号池渠道绑定的账号没有真正参与转发 | p5X（先出方案） | 待建 |
| R90 | 实例域名/DNS、节点更新、备份新建和保留天数、手动加标记消息仍要二步验证，去掉 | p5T | `fix/step-up-trim-20261228` |
| R93 | 审计日志和审计链仍在日志库，ClickHouse 下显示 Not supported | p5R（R83 之后） | — |
| 自动封禁 | 阈值、窗口、开关没有设置界面（风险控制页只读） | p5T（已写完，返工中） | `feat/auto-ban-settings-20261228` |

### 核对代码后更正的结论

- R69：`service/token_counter.go:143` 对 Claude、Gemini 和未知家族按每字节 4 token 预留，真实约 0.25–0.35，所以预扣是实际的 12–16 倍。3.5MB 的 Opus 请求预留约 210 美元，分组倍率 2 时 420 美元；60KB 的请求也会落进长上下文高价档。由 12-12 的 `2599f3544` 引入，`41afbefd9` 只修了 OpenAI 和内联媒体。改法：小请求用 `tokenkit.EstimateFamily`，大请求抽样，留 1.3 倍余量，上限每字节 1 token。
- R74：`service/edgeworker`（握手、快照同步、租约、离线队列重放）只有测试在用，`main.go` 没有边缘节点启动方式，所以「不连数据库的 worker」现在跑不起来。服务端接口 `/api/edge-node/*` 已在 main。
- R85：渠道出口校验只收 `cluster_node`（`model/proxy_egress.go` 的 `validateEgressPolicyReferences`）。订阅节点和分组启用后只有账号能选，渠道只能手填代理地址。还缺轮询选项和「全部不可用时改为直连」选项。
- R99：核对通过。按节点名加启动编号认领租约、只清同名节点的旧启动、不动其他在线节点，有 `TestChannelCapacityRedisNodeIsolation`（含真实 Redis）；租约 30 秒过期（`service/channel_capacity.go:28`）；并发组共用一个池有 `TestChannelConcurrencyGroupSharesPoolAcrossKeys`。

### 当天新发现的缺陷

- 改用户资料时请求里没带 `group`，后端会把分组和备注清空，并让该用户的会话失效（`EditWithTx`）。手机版 `user-self-edit.spec.ts` 偶发 401 就是它。修法：没带的字段不写，带了空值才清空（p5X，随 #260）。

### 合并批次

1. #265 发布拆分（已合并，发布中）。
2. #253 加 #260：凭证和代理整页重做、系统信息、渠道设置说明、订阅等级、行图标、自动封禁设置、并发数字、改用户资料的修复。
3. R51、R61、R69、R83/R89、二次验证精简、R53、凭证元数据失败逐条指名。
4. R67、R68、R71、R85、R86、R93，然后 R74、R77/R52、R79、R13、R24。
