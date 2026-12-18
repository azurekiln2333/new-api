# Reduce long-context gateway CPU overhead

## Goal

Reduce CPU work and memory allocations for the user's current single-node, 2-core/2-GB deployment serving roughly ten concurrent long-context requests. The observed relay error is `system_cpu_overloaded`, with 93.5% reported usage versus a 90% threshold. The user explicitly requested immediate performance optimization on 2026-12-08; the earlier five-node handoff is obsolete for this diagnosis.

## Requirements

- R1. Identify concrete repeated or superlinear work on the long-context relay path. Distinguish source-proven cost from the still-unmeasured production CPU profile.
- R2. Preserve request bytes/fields where required, protocol behavior, cancellation, authentication, upstream usage, pre-consume/settlement/refunds, pricing, limits and log retention/visibility semantics.
- R3. Optimize only verified hot-path work. Keep the CPU protection threshold and defaults unchanged; suppressing overload errors does not establish a performance improvement.
- R4. Use hosted GitHub Actions for product execution. Compare the same deterministic long-context fixtures and benchmark commands before/after on the same runner, with `GOMAXPROCS=2`; record time/op, bytes/op, allocations/op, and profiles when useful. Include short requests and varying inputs, not just repeated cache hits.
- R5. All code/workflow changes use a feature PR. Require focused regressions, affected module independence checks and final-head CI before merging. Billing rules apply before reviewing or editing token counting and usage paths.

## Acceptance

- [ ] Source-level hotspot and preserved contracts recorded with paths and line numbers.
- [ ] Focused regression cases prove semantic equivalence, including relevant boundary/error/cancellation behavior.
- [ ] Hosted baseline and changed measurements use identical fixtures; measured improvement and limitations are reported without claiming an unmeasured 100000x speedup.
- [ ] Independent review and all required final-head CI pass; integration and release results recorded separately.

## Scope

Worktree: `E:/MyNewProjects/Temp/new-api-long-context-perf-20261208`; branch: `perf/long-context-cpu-20261208`; base: `7de9ebb39749cc199258fb76f249851d6eb7dd56`.

Existing takeover PRs remain owned separately. Pi retry classification is a parallel tooling repair, not proof that server CPU overhead is fixed. Production sampling awaits an actual connection/profile source; code investigation and hosted verification proceed independently.

## 2026-12-12 — gateway-side optimisation is mandatory (user)

User: "2C2G能承载的并发上限是多少 能不能通过优化1000倍性能突破并发上限 / 我没钱买高性能服务器 / 你是必须要在网关侧进行性能优化 而不是在我本地跑的agent改prompt让他们停下来 我站内1000人你根本无法控制他们用agent做什么". Client behaviour cannot be changed; the site has about 1000 users sending agent traffic, with 600k–900k-token requests (production logs show prompt_tokens 853,712). Production hit `system_cpu_overloaded` at 93–99.9% CPU on 2026-12-11/12.

Required, in this order, each with before/after CI benchmarks at GOMAXPROCS=2 on 2.5 MB / 600k-token fixtures plus short requests:
- R6. Measure first. Collect a 10-minute production CPU profile (pprof behind root auth, off by default, enabled by env or console switch) during agent load, and publish the top CPU and alloc stacks in `research/`. Every later item cites its share of that profile.
- R7. Incremental token counting. Agent clients resend the whole conversation every turn. Cache token counts of message prefixes per conversation (`prompt_cache_key` / session header / hash of the leading messages) and count only the new suffix. Pre-consume may use the cached count plus the suffix; settlement keeps using upstream usage exactly as today (billing rules unchanged; read `.agents/rules/billing.md`).
- R8. Pass-through without full re-marshal. When no conversion or body change is needed, forward the original bytes and patch only the fields the gateway must change (model mapping, injected params) with byte-level edits instead of decode→struct→encode of the full 2.5 MB body.
- R9. Request-filter scanning. Blocked-word scanning runs in Go on the user-authored segments the filter is configured for (last user message by default). It does not scan tool outputs or the whole history in the JS runtime on every turn, with a configurable scope. Existing filter semantics for the configured scope stay identical.
- R10. Logging. Raw request capture and debug body logging of huge bodies are capped or summarised by default, keeping a hash and size, and never copy the full body more than once per request.
- R11. Overload behaviour. Under CPU pressure, short requests and in-flight streams keep priority over admitting new giant requests (admission by body size), instead of rejecting everything at 90%.
- Acceptance: the profile-backed table "before / after CPU per 600k request, allocations, p50/p99 added latency" is in the PR. Production shows no `system_cpu_overloaded` at the same traffic after release. Byte-level forwarding is proven equal to today's upstream request for every protocol path touched (golden tests).
- Decisions after the user asked which of the four steps can be cut ("这些事为什么都是必要的 有没有可以砍掉"):
  - JSON: keep reading the few fields routing, validation and billing need (model, stream, max-tokens family, n). Drop the full decode→re-encode whenever no protocol conversion is needed, using byte-level reads and patches (R8).
  - Token counting: drop full local tokenization before the request. Pre-consume uses a safe byte-based upper-bound estimate (or the R7 cached prefix + suffix). Settlement uses upstream usage as today. Local counting runs once, after the response, only for channels whose upstream returns no usage. The billing.md pre-consume safety rules still hold.
  - Blocked words: keep scanning every user-authored message (scanning only the last one would let a client hide text in fabricated history). Cache the verdict per message hash so each message is scanned once across turns, and run the scan in Go instead of the JS runtime (R9).
  - Raw request log: optional debugging data, not needed for relaying. Large bodies store size, hash and a capped head/tail by default; full capture stays an explicit admin choice (R10).
- Correction (user: "原始请求日志是要优化而不是直接砍掉 … 我这个不是为了安全审计做准备的吗 你得优化啊"). The R10 summary-only default above is withdrawn. Raw request logs stay complete: the security audit center (`12-12-security-audit`) links to them by request_id. Optimise without losing content:
  - Store each distinct message once, content-addressed by SHA-256 of the canonical message bytes. A request record stores the ordered list of message hashes plus its non-message fields. Agent clients resend the same history every turn, so each turn stores only its new messages, and the full original request is reconstructable byte for byte (golden test).
  - Capture the original body bytes once from the buffer the relay already holds, with no extra copy and no re-marshal.
  - Write asynchronously through a bounded background writer with compression (zstd), off the request path. When the queue is full, record a "capture dropped" marker and never block or slow the request.
  - Existing retention, capacity limits and admin capture settings (#73) keep their meaning and are applied to the deduplicated store. Migration is additive, verified on SQLite, MySQL and PostgreSQL and on the log database. The audit page and the existing raw log viewer show the reconstructed request unchanged.

## 2026-12-12 additions (aligned with agy wAC:pP; facts verified on origin/main)

- R10 session binding (user: "同会话的消息要和会话id绑定的 因为 你凭借单条消息你审查可能压根审查不来什么特征 需要结合上下文"). Message bodies stay content-addressed by SHA-256. Every request record also stores session_id, user_id, token_id, turn number and request_id. session_id comes from an explicit identifier first (`prompt_cache_key`, `previous_response_id`, session headers). Without one, the request joins the chain of the latest request of the same (user_id, token_id) that shares the longest message-hash prefix.
- R9+R10 share one pass. A single lightweight byte scan produces the message slices and their SHA-256. R9 (blocked-word verdict cache) and R10 (deduplicated raw log) both use it, so there is no second parse.
- R9 double scan. `plugins/tasks/request-filter/plugin.js:421,427` exports both `ingress` and `egress`, so a large request is scanned twice. `egress` exists for text added after ingress (for example a parameter override). It must skip re-scanning when the body is unchanged since ingress and scan only the changed or added segments otherwise.
- R9 allow-and-flag observe mode (user: "能不能做一个开关 就是我打开这个插件 插件是启用的状态 检测到有请求命中违禁词规则 但是支持设置放行或拦截 但是 要在通用日志醒目标注出来疑似"; ship in parallel with R9 Go fast path + `12-12-security-audit` D9):
  - Add an explicit hit-action setting to `plugins/tasks/request-filter/plugin.js` (following `docs/plugin-api/v1.md` bilingual wording conventions) and its R9 Go fast path: **`reject`** (default, hard-block as today) vs **`observe`** (allow & flag suspected).
  - In `observe` mode, the plugin stays enabled and runs the same Go fast-path + per-hash verdict scan; when a rule/keyword matches, it returns `action: "continue"` (allowing the request to reach upstream) while recording the hit in `findings` with an explicit suspected/observe marker on the existing `relay/common/request_plugin.go` record/step (never adding a second store).
  - Privacy red line: keep raw matched keywords and internal rule IDs in admin-only `adminInfo.request_plugins` (`Steps`); NEVER expose raw internal filter rules or matched keywords to regular non-admin users in public log responses.
  - Pair with `12-12-security-audit` D9 (admin-only prominent `Suspected` / `疑似` badge in general Usage Logs + Security Audit ingestion) so both land together with zero conflict.
- R8 hotspot 1. `service/channel_goal.go:150` `ApplyGoalTurnConstraintFromRequest` runs a second full `common.UnmarshalBodyReusable` of the body after the distributor already scanned it, only to read the rare `client_metadata`. Merge this into the distributor's single top-level scan.
- R8 hotspot 2. `relay/responses_request.go:39`, `relay/compatible_handler.go:33`, `relay/claude_handler.go:32` and `relay/gemini_handler.go:34` run the reflective `common.DeepCopy` of the whole request before checking pass-through (`:55`, `:62`, `:68`, `:58`). The pass-through / byte-patch path must skip the DeepCopy, and conversion paths copy only what they mutate.
- R8 compatibility red line (user: "转发层能省则省但一定不能影响现有功能 现有请求头透传覆盖请求体透传覆盖的功能都不能受影响"): every existing header passthrough/override (`header_override`, plugin header patches) and body passthrough/override (`PassThroughRequestEnabled`, `PassThroughBodyEnabled`, `param_override`, `RemoveDisabledFields`, model mapping, reasoning suffix, `FinalizeResponsesRequest`, and request-plugin patches) MUST preserve exact semantics, verified with golden tests covering both overridden and plain passthrough cases.
- R7 confirmed by the user: no per-channel "returns usage" flag. Pre-consume always uses the byte-length upper-bound estimate. Settlement uses upstream usage. An exact local count runs once, after the response, only when upstream returned no usage.
- R10 cross-DB retention GC (guardrail): do not maintain hot `ref_count` row locks on the write path across SQLite, MySQL, and PostgreSQL. Track chunk liveness lazily (e.g., `last_seen_at` refreshed on dedup hit plus background GC verifying no surviving request row still references the hash) so deleting an old turn never removes a message chunk still needed by newer turns in the same session.
- R6 / R10 settings conflict guardrails (verified on codebase):
  - `common/pprof.go` already exists and calls `pprof.StartCPUProfile` when CPU exceeds threshold. Because Go allows only one active CPU profile at a time, R6 root-only on-demand pprof MUST coordinate/mutex with `common/pprof.go` (never run two concurrent `StartCPUProfile` calls) and keep existing `PPROF` env compatibility clean.
  - `web/src/features/system-settings/maintenance/log-settings-section.tsx` already exposes `log_setting.request_content_enabled`, `log_setting.request_content_max_bytes`, and `log_setting.request_content_capacity_bytes`. R10 reuses those exact keys (no duplicate setting keys) and clearly aligns `request_content_max_bytes` semantics for deduplicated storage (e.g. per-message/capture safety bound without silently truncating normal multi-turn deduped history).

## 2026-12-12 recovery and approved fast-release continuation

- Resume root wAC:p1A from codex-p1A-recovery.md and live PR state; do not read old session logs. Keep p1B/p1C/p1D/p1E working continuously within separate ownership boundaries. Prioritize #113/#116/#118 CI, merge green reviewed heads and follow Docker releases.
- #118 viewer contract uses turn_seq as the sole viewer order/key; retain Messages / Tree / Raw after parsing original JSON. Session response uses ApiSuccess message envelope; raw request endpoint returns original octet-stream bytes with SHA header. Send final source SHA and DTO to wAC:p14/p18; no real session E2E evidence has been established.
- User-approved Plan A: local checks only through E:/MyNewProjects/Temp/local-ci-tools/verify.ps1 after env.ps1. Shared deps, E-drive caches, serialized memory-capped execution, per-run artifact/junction cleanup are mandatory. Non-core UI may push tests and implementation together; security, concurrency and billing retain cloud three-database checks and independent review. Docker server release must not wait for macOS packaging.
- #116 passed final CI48950794345 and performance48950794359; merged as 3de2bc138d0283564492e38421e1feaae89b13ad. Docker release48956795465 succeeded; its worktree was moved to ARecyclerBin and its merged branch removed.
- #113 add CPU sampler ownership, auth-before-body checks, exact profile process-local route policy and public image GET body-free admission. #118 fix capacity reclamation, dropped-session metadata/precedence and one-pass raw digest; benchmark must wait for true async raw durability. Preserve approved legacy projection fallback and its capacity accounting on raw drop.
- #113 final source 6e850d35c passed independent review, CI48967132381 and performance48967132401; merged as 9d0d671199804423b68b08c167d43a7704ea7596. Track Docker48973076708 and the subsequent #129 release48973505340 separately from the completed source/CI acceptance. Production profile and same-traffic CPU acceptance remain unmeasured.
- #118's corrected durable benchmark demonstrates a regression: run48962059690 measured long capture 4.8995x, durable pipeline 4.8950x and read 6.2737x baseline time. Preserve fixture F59B5121AD7C19DADB48A5CD96377E8A1720F653B5991605F595AC013BEA24A1 and compare actual final artifacts; a successful benchmark job is not performance acceptance. Narrow follow-up work comprises per-scanner canonical decoder reuse, bounded metadata/write batches with verified dedup hits, bounded chunk reads, and asynchronous-writer cleanup synchronization.
- Approved local verification now uses frozen wrapper v2.2 SHA8B7629BB581042EDA524431DDC38339515E82FC6262DA583A40C09E3E7390BC2 with exact GoRun selectors and package paths. The global coordinator assigns a single ready slot; waiting owners continue source work. R57 remains limited to Card and index.css, with existing destructive-accent compatibility inside those two files.

## 2026-12-14 owners (user: "性能 优化做好 2C2G让它能承载更多的并发")

- Done and merged: R9 (#115 request-filter verdict cache and shared scan), R10 (#118 raw request dedup with session binding).
- R6 measure, R7 incremental token counting, R8 pass-through without re-marshal (hotspots 1 and 2): owner wAC:p1S, same code area as the R69 pre-charge investigation (pre-consume estimate). R6 profile first; every later change cites the profile and a before/after benchmark on the same fixtures.
- R11 overload priority: merged into takeover R68 (queue under CPU overload, switchable, default on), owner wAC:p1A.
- Pi cap applies: at most 2 Pis per root until R68 ships.
