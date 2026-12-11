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
