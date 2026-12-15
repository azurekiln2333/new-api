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
