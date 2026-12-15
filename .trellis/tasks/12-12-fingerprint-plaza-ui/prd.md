# Privacy-safe Fingerprint Plaza indicator UI

Parent: `.trellis/tasks/12-08-agent-work-takeover` → `.trellis/tasks/12-12-fingerprint-plaza-and-mapping`. Owner: wAC:pZ. Implementation boundary: `E:/MyNewProjects/Temp/new-api-fingerprint-plaza-ui-20261212`, branch `feat/fingerprint-plaza-ui-20261212`, base `c9d69e57a`. p12 exclusively owns backend implementation in the separate backend worktree.

## Frozen contract

Consume `GET /api/model-fingerprints?group=<exact concrete group>&model=<optional exact model>`. Success envelope is `{success:true,message:"",data:{items:[...]}}`; read exactly `data.items`, whose items contain only `{model_name,match_percent,min,max,sampled_at}`. `sampled_at` is Unix seconds. No other response fields are consumed or surfaced.

Only request when a concrete Model Square group is explicitly selected and is not `all`, `auto`, empty or missing. Validate the group against the current pricing `usable_group` and model `enable_groups`; otherwise omit the request. Backend independently uses `IsUserSelectableGroup`; unauthorized/unknown explicit groups are rejected and must not widen/fallback. Bind query caching to viewer user ID, role, session ID and selected group; pass `AbortSignal`; remove stale prior-group/viewer data immediately. Keep this cache separate from `/api/pricing` and perf-metrics caches. Card/grid uses one group-wide query (omit `model`) and filters the public result to exact eligible catalog models; detail route may request one model.

Backend returns only latest public aggregates from the highest currently enabled public route priority tier, weighted by `Weight+10` using calibrated measured `Probability`; it excludes nil/manual/mixed/uncalibrated samples. Freshness is 24 hours inclusive; future timestamps excluded. UI consumes the aggregate only, never reconstructs route candidates or weights.

A valid finite `match_percent` from 0 through 100 is data; zero renders `0%`. Missing, non-finite, out-of-range, stale or future samples render no badge. Thresholds are fixed: >=90 green; >=70 and <90 amber; <70 red. UI language must call this a reference-consistency measure, not authenticity, provider quality, request success or routing probability. Detail copy shows percentage, min/max and relative check time from the DTO.

## User-visible requirements

- Card list shows a compact circular match percentage for measured models only. Preserve card height, pricing, performance strip, copy action, click/keyboard detail navigation.
- Model details overview shows “Group fingerprint match”, percentage, range, relative freshness and clear reference-consistency explanation. No channel IDs/names/counts/URLs, mapping, spoof alert, status/error, sample provenance, or admin fields.
- Existing group selector/filter remains authoritative; no new group modes or changes to pricing/filter semantics.
- Reuse shared `ResourceUsage` ring with backwards-compatible quality tone/compact props. Apply the 24-hour freshness and finite 0..100 checks as a display gate without recomputing backend aggregation.
- Add focused cases to the existing pricing card test for API group gating, response envelope/projection, identity/query isolation, abort signals, stale-cache clearing, expiry and threshold boundaries.
- All new copy is translated in en/zh/zh-TW/fr/ja/ru/vi via the approved locale script.

## Scope exclusions

No backend, migration, controller, service, router, settings, authorization, relay, billing, E2E runner/workflow or `usage-logs` changes. No generic/global cache changes, pricing endpoint or model catalog DTO changes, dependency, or new shared UI framework. No commit or push by the implementation slot.

## Acceptance

- Focused tests prove no request for all/auto/empty, exact concrete-group URL, query key isolation by viewer and session, abort signal, group-switch stale-data clearing, rejected explicit group without fallback, and `data.items` parsing only.
- Presentation tests cover absent/invalid/future/>24h omission, inclusive 24h, valid zero, 69.99/70/89.99/90 threshold boundaries, range/timestamp/reference wording, and accessible names.
- Existing model card interactions, prices, performance badge and detail content remain unchanged; add cases to `web/src/features/pricing/__tests__/model-cards.test.tsx` first.
- Root receives the complete UI diff, focused hosted/browser requirements, privacy field allowlist and remaining dependency on p12 backend E2E before integration.
