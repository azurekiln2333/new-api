# Execution — fifth team (`wAC:p1A` Codex + 4 Pi on `newapi/deepseek-v4.1-flash`)

Dedicated gateway performance team in `wAC:t8`, handed over from `wAC:pY` so Team 3 finishes and merges its 5 open PRs without delay. No long-context token gate applies to these Pis; keep sessions lean so they add minimal load to the 2C2G gateway.

## Mandatory rules

1. Read `AGENTS.md`, `.trellis/tasks/12-08-long-context-cpu/prd.md`, `.trellis/tasks/12-08-long-context-cpu/design.md`, and `.agents/rules/billing.md` (mandatory for Slice 2 / R7–R8).
2. All product builds, tests, formatters, `GOMAXPROCS=2` benchmarks (2.5 MB / 600k-token + short fixtures), and 3-database checks (SQLite, MySQL, PostgreSQL + log DB) run in **GitHub Actions only** — no local product execution.
3. Open each PR tests/benchmarks-first so Actions records the baseline red/metrics before pushing implementation.
4. Preserve exact protocol semantics, billing safety invariants, and cross-DB compatibility. Batch releases when several PRs are green to avoid unnecessary Docker pull/restart CPU spikes on the 2C2G production node.
5. Keep `herdr` status waits active on all 4 Pis; never prompt `wAC:pN` (Claude, resting for quota reset) unless a user decision is required or a task is blocked over 1 hour.

## 4-Pi Parallel Ownership (Zero File Overlap)

| Pi Pane | Worktree / Branch | Scope & Owned Files | Dependencies / Coordination |
|---|---|---|---|
| `wAC:p1B` | `E:/MyNewProjects/Temp/new-api-perf-pprof-overload-20261212`<br>`perf/pprof-and-overload-20261212` | **R6 + R11**: Root-only pprof switch (off by default, env/console toggle, audited); body-size-aware overload admission in `common/system_monitor.go` & `middleware/performance.go` (keep 90% defaults, prioritize short requests & in-flight streams over new giant requests); deterministic 2.5 MB + short benchmark fixture helper | Independent — merge 1st so 10-min production CPU profiling can run ASAP |
| `wAC:p1C` | `E:/MyNewProjects/Temp/new-api-perf-hotpath-20261212`<br>`perf/relay-passthrough-and-token-20261212` | **R7 + R8** (read `.agents/rules/billing.md` first): Merge `service/channel_goal.go:150` into `middleware/distributor.go:423` single scan; skip `common.DeepCopy` on passthrough/byte-patch paths in `relay/{responses_request,compatible_handler,claude_handler,gemini_handler}.go`; byte-level same-protocol passthrough & field patching with golden tests; O(1) byte-length upper-bound pre-consume with lazy post-response exact `tokenkit.Count` only when upstream returns no `usage` | Independent — merge 2nd for largest immediate CPU reduction |
| `wAC:p1D` | `E:/MyNewProjects/Temp/new-api-perf-filter-go-20261212`<br>`perf/request-filter-go-cache-20261212` | **R9 + Shared Message/Hash Extractor + Allow-and-Flag (`observe`) mode**: Single lightweight zero-copy message-slice + SHA-256 extractor (shared contract for R9 & R10); Go fast path for `request-filter` scanning every user-authored message with per-hash verdict cache (preserving plugin instances & `relay/common/request_plugin.go` record format); `egress` skips unchanged bodies and scans only added/changed segments; add `reject` (default) vs `observe` (allow & flag suspected -> `action: "continue"` + suspected marker in `Findings`/admin `Steps`, keeping matched words/rule IDs admin-only) to both `plugins/tasks/request-filter/plugin.js` (per `docs/plugin-api/v1.md`) and the Go fast path | Own shared extractor interface; agree exact Go signature with `wAC:p1E` and suspected-marker shape with `wAC:p14` (`12-12-security-audit` D9) so R9 + Usage Logs prominent admin `疑似` badge ship in parallel |
| `wAC:p1E` | `E:/MyNewProjects/Temp/new-api-perf-rawlog-dedup-20261212`<br>`perf/raw-log-session-dedup-20261212` | **R10**: Content-addressed SHA-256 + zstd deduplicated raw request store consuming `p1D`'s extractor (replacing full-body `any` decode in `common/request_content.go`); `session_id` / `user_id` / `token_id` / turn / `request_id` binding (explicit session id first, else longest prefix match); bounded async background writer with drop marker; lock-free cross-DB retention/capacity GC (`last_seen_at`, no hot `ref_count` row locks, verified on SQLite/MySQL/PG + log DB); reconstructed `request_id` and `session_id` readers | Consume `p1D`'s extractor signature; align `session_id` / reader contract with `wAC:p14` (`12-12-security-audit` C2/D3/D5) |

## Merge Order

1. `p1B` (R6 + R11) → deploy/capture 10-min production pprof profile into `research/`.
2. `p1C` (R7 + R8) → record before/after `GOMAXPROCS=2` benchmarks and verify zero billing regressions.
3. `p1D` (R9 + shared extractor) → record before/after `GOMAXPROCS=2` benchmarks.
4. `p1E` (R10 dedup + session binding) → rebase on `p1D`'s extractor, verify 3-DB fresh+upgrade+idempotent migrations, unlock `wAC:p14`'s C2/D3/D5 integration.
