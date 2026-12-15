# Fingerprint Plaza UI design

## Boundaries

- Read-only public projection in pricing feature. No backend changes; no `usage-logs` changes.
- Shared `ResourceUsage` ring is the existing circle-progress UI. Reuse it with a compatible opt-in semantic quality tone; do not add another ring implementation.
- Extend `ModelCardGrid`/`ModelCard` and existing `ModelDetailsDrawer`/`ModelDetailsContent` data props. Keep details page on its existing selected group or omit if no concrete selection is present.
- One pricing-feature hook owns DTO request, runtime validation, exact group query key, viewer identity key and response expiry. It is not the pricing catalog/performance cache.

## Data flow

`useAuthStore` identity + `useFilters().groupFilter` + `usePricingData().usableGroup` -> `useModelFingerprints(group, exact requested model names)` -> abortable `GET /api/model-fingerprints?group=...&model=...` -> validate the `common.ApiSuccess` envelope's `data.items` projection -> map only allowlisted five public fields keyed by exact model name -> existing card and details composition.

Gate query with a concrete group: `group !== FILTER_ALL`, `group !== 'auto'`, nonempty exact membership in current `usableGroup`, and model names nonempty. No request during initial pricing/group/auth loading; when any identity/group changes, React Query observer cancels obsolete work, previous data is not selected, and no prior group fallback is rendered. Cache key includes user ID or guest marker, role, session ID, group, and exact model-name list; remove old viewer/group query data on identity/group change to avoid retaining sensitive selection results. Backend remains the authority for group access.

Validate `data.items` as an array. For each row, admit only `model_name` string and finite `match_percent/min/max/sampled_at` with percent/range in 0..100, min <= max, sampled_at > 0 and not future. Ignore every unrecognized field by projecting a fresh five-field DTO. Only samples with `now - sampled_at <= 86400` qualify. Missing/invalid rows disappear; `match_percent === 0` is retained. Recheck expiry at render time and schedule a scoped refetch at the nearest sample's expiry, bounded with a minimum timer interval; never keep stale display after 24h even when the background request fails.

## UI

- `ResourceUsage` gains an optional tone/color override and optional accessible label. Defaults must preserve existing dashboard/system-info resource semantics and all existing call sites.
- Model card gets the optional fingerprint projection and concrete selected group. Place compact ring + `match_percent%` near existing performance/status indicators without changing fixed card dimensions. Tooltip is keyboard focusable and contains only translated “Reference consistency” plus min/max and relative `sampled_at` time. Accessible name identifies “Group fingerprint match” and percent; SVG remains decorative.
- Details overview accepts the same optional public DTO and renders only translated reference-consistency title/explanation, match %, range, relative time. It must not alter the separate request-time performance summary.
- Reuse `Progress`/`ResourceUsage`, `Tooltip`, existing Detail composition. No channel identifiers, route details or admin warning surfaces.

## Tests

Extend `web/src/features/pricing/__tests__/model-cards.test.tsx` with a focused fixture for pricing envelope responses and viewer/session stores. Assert exact request URL, omitted request for all/auto, exact-group and exact-model query key isolation, viewer change isolation, AbortSignal, selected-group revalidation, error/no fallback, the exact five-key projection, `0` retained, missing/invalid/future/older-than-24h omitted, boundary at 24h, 69.99/70/89.99/90 color contract, and details display with no private field even when the mock includes extras. Keep existing perf mocking and card click/keyboard tests.

Browser cases belong to the existing `e2e/web/tests/homepage.spec.ts` only if pricing browser helpers already support the API setup; otherwise prefer existing pricing Playwright suite if one exists. Do not add a new broad E2E scaffold; root/p12 owns backend-backed privacy contract/browser setup.
