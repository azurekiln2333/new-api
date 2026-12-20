# Implementation plan

1. Lock shared ownership protocol before touching code: use p3W's `design.md`, keep the exact owner/member strings, boot fencing, per-node/per-boot indexes, server-time scores, and the one common bounded reconciler. Publish a short interop note to the Team 5/Team 6 handoff folder. No local duplicate purge or lease path.
2. Check the current p42 projection changes and implement the administrator HTTP action in a new controller file; register the ChannelOperate route, keep the existing GET and `maxChannelConcurrencyIds=200` contract untouched, and add permission/API regressions in existing suitable test files plus at most one new controller test file.
3. Add a page-wide `ChannelsProvider` action that serializes requests, cancels superseded concurrency/Key/model-route reads, runs the authorized reconcile operation, then invalidates/refetches active page, detail, and mounted Key/model-route consumers. Do not recompute projection totals in UI or overwrite query-owned samples from the mutation response.
4. Add a visible toolbar button with pending state and translated success/failure toast; extend the existing `table-refresh.test.tsx` for 201+ page batching, duplicate-click prevention, failure, active detail/Key projection and stale completion after page/session change. Add one real-admin Playwright E2E spec using existing `loginAsRoot` and fixture API contracts.
5. Add exactly the new UI keys to seven locales, leaving `web/scripts/add-missing-keys.mjs` unchanged.
6. Review all diffs for Team 5/42 ownership boundaries and protected P0 invariants. Run only `git status --short` and `git diff --check`; don't run product tests/builds locally. Record exact test selectors and required hosted Redis/three-database/browser acceptance in the external handoff named `handoff-20261217-concurrency-refresh.md`, final line `STATUS: DONE` once authored source and tests are complete.

## Continuation result (p43, 2026-12-17)

- Steps 1-7 authored in the worktree: sole POST adapter -> service.ReconcileChannelCapacity, shared useRefreshChannelConcurrency with abort/session/attempt guards and projection registration, toolbar/details/multi-Key button, seven locale keys, controller/router/Vitest/Playwright coverage.
- Static only: git diff --check clean, git status shows task paths only; no commit/push/tests/builds. Pending p3V fixes on p3W internals are listed in handoff-20261217-concurrency-refresh.md; no second reconciler added.
