# Fingerprint Plaza UI implementation plan

## Approved retained-WIP continuation — wAC:pZ, 2026-12-13

Smallest gap: finish the existing public indicator without recreating the catalog, details drawer, fingerprint detector or backend. The frozen five-field `data.items` DTO remains unchanged. The read boundary validates/projects the DTO; the scoped hook owns viewer/group/model-list cancellation, cache isolation and expiry; the existing card/details composition owns display. Reuse `ResourceUsage`, its SVG, shared Tooltip, CopyButton and Sheet.

Expected source changes: the retained pricing API/types/hook, indicator/card/grid/details/index and ResourceUsage; focused regressions in the existing model-cards suite; seven locale files through a narrowly scoped translation script. Add one real-backend Playwright spec after Queue1 handoff. No model-pricing editor, models/routing, usage-logs, authentication flow, backend, database, CI or runner changes. Keep all other owner edits.

Execution update: root wAC:pJ owns the single v2.2 verification slot and Git/CI/release. This worker writes source/tests only and reports SOURCE READY with SHA-256s; it does not run tests, typecheck, lint, build, install, commit or push. Root runs i18n sync and actual red/green checks. Queue2 starts immediately after Queue1 report. Backend fixture questions are recorded while unaffected work continues.

- [ ] Confirm parent takeover task is active; start this child task only after PRD/design review.
- [ ] Implement five-field public DTO type and `getModelFingerprints(group, models?, signal?)` in `features/pricing/api.ts`; parse `{success,message,data:{items}}` and project only allowed fields.
- [ ] Add a pricing hook keyed by viewer ID/role/session, exact selected group and requested model set. Gate all/auto/empty/unauthorized-to-UI-usable-group; use AbortSignal; clear viewer/group query data on identity/group transitions; enforce 24h inclusive freshness and future rejection, including expiry refetch.
- [ ] Reuse shared `ResourceUsage` ring with backwards-compatible quality color/accessibility options. Add a small `ModelFingerprintIndicator` feature component using shared Tooltip and exact threshold colors.
- [ ] Thread only the public aggregate from the pricing page through card-grid/card and selected model details. No table change unless the existing UI view toggles actually select table; preserve all current pricing/perf data flow.
- [ ] Add focused regression cases to `pricing/__tests__/model-cards.test.tsx` for query gate/key/signal/error/projection/freshness, thresholds, zero, card and details copy/privacy, and preserved interactions.
- [ ] Add all new UI translations to the sanctioned `add-missing-keys.mjs` script for seven locales; run `bun run i18n:sync` via the path-safe v2 wrapper's focused frontend invocation after coordinating scope (never direct locale writes, bare Vitest, install, or parallel local checks).
- [ ] Review component reuse, public DTO allowlist, `usage-logs` exclusion, worktree diff, and git status; report files/results to wAC:pY for root-owned review/commit/push.
- [ ] Root/p12 supplies final backend contract tests and real-backend E2E; do not claim privacy acceptance solely from mocked frontend tests.
