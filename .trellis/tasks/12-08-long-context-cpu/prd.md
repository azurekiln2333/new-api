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
