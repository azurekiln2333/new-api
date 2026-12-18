# Design: model + Key routing priorities

Status: product semantics confirmed by the 2026-12-04 brief, sections 2.1 and 4. This document supersedes the previous channel-only design for this task. It defines data/API/runtime contracts; it does not authorize source edits. Key settings and the cross-node allocator remain coordinated with `12-03-key-capacity-accounting`.

## 1. Identity and scope

A route candidate is `(channel_id, key_entry_id)`. `key_entry_id` is a positive signed `int64` in storage and Go. Every JSON/API/frontend transport represents it as canonical decimal text (`"9223372036854775807"`), never a JS number. Parsing rejects zero, negative, non-decimal, overflow, and noncanonical spellings. Allocation position and credential are not identity. A single-key channel resolves through its persisted allocation identity too; an unpersisted legacy candidate cannot be saved as a stable custom route until it has an allocation ID.

A policy scope is the exact `(model_name, concrete_group)` pair; empty group denotes all-groups configuration. Compute a digest from a length-prefixed encoding of exact UTF-8 model bytes and group bytes; use the digest as an equality key for portable MySQL collation behavior, and validate stored exact model/group bytes when reading. `auto` is not a persisted concrete group. Existing request code expands it and resolves the policy separately per concrete group in its existing order.

Policy resolution for a request is:

1. explicit concrete-group model policy;
2. explicit all-groups model policy;
3. inherited channel priority/weight and current eligible allocation order.

Key `allowed_groups` is a separate access restriction. Unset/empty inherits the channel's groups; a nonempty list must be a subset of the channel group set. It filters the actual runtime candidates as well as the view. It must not alter billing group, bind grants, or widen old access.

## 2. Persisted policy

Use an additive schema, with exact table/struct/API names finalized in the implementation handoff. Logical rows are:

### Scope state

Keyed by the exact model/group digest. Store exact model/group, mode (`inherit` or `custom`), monotonically changed revision/update time, and nullable state needed for CAS. The row may be absent, which means inherit. Do not infer `custom` from a drag draft or the mere existence of a Key-order override.

### Candidate entries

Keyed by `(scope_digest, channel_id, key_entry_id)`. Store explicit order/tier for the custom plan and any per-model route-disable state for the individual Key. IDs are bigint/int64; tier/order are bounded signed integer sort values. Preserve disabled and temporarily ineligible entries in place. New candidate discovery must not silently rewrite the committed list.

### Channel-level model disable

Store separately from per-Key disable, by `(scope_digest, channel_id)`. It excludes every Key of that channel for this model/scope, without changing model or Key catalog membership or order. A Key-level disable excludes only its allocation. Disable rows are orthogonal to route mode and custom order. If an explicit group disable conflicts with all-groups settings, the same specificity precedence applies; effective disable is inherited unless a more specific explicit state overrides it. All-groups operations never rewrite a group's state.

### Inherited within-channel Key order

Store optional model/scope-specific Key ordering without making the model scope custom. Apply it only after live channel-tier/weight resolution; it orders eligible Keys inside the channel but cannot move the channel across tiers or make it a channel-dispatch peer. Resetting it returns to the current existing Key selection behavior for inherited mode.

All inserts/updates/removals use full exact model/group identity. Avoid GORM struct predicates for empty group values. Use portable transactions and additive migrations across SQLite, MySQL >=5.7.8 and PostgreSQL >=9.6. Never delete historical/temporarily ineligible allocations merely because they disappear from today's candidate snapshot.

## 3. Candidate construction and route semantics

### Eligible candidate source

Start with current routable channel/model/group candidates using existing candidate selection and exact-vs-alias fallback. Expand each channel into active persisted allocations, then apply the same existing and confirmed restrictions as normal request selection:

- channel enabled/status and model/group ability;
- exact model capability, GroupModels and existing alias/mapping resolution;
- allocation active status, saved model scope and mapping mode;
- Key allowed-group restriction;
- bound-user ownership/exclusivity;
- channel/Key model-specific disabled state;
- channel filters, task plugin identity, budget eligibility, pins and affinity.

A route override is ordering, not authorization. It cannot create an ability, ignore a bound Key, make a disabled channel/Key active, bypass model mapping or budget rejection, or expand a Key's group/model scope.

### Inherited mode

For each concrete group, compute channel tiers from the current effective model-channel priority resolution and channel weights (existing behavior). A channel's aggregate weight participates once per channel; splitting it into multiple Key candidates must not multiply its weight. Select a channel according to that tier's established weighted behavior, then select its eligible allocation according to the optional model-specific within-channel Key order or legacy configured Key selection. If local candidate admission rejects a Key, continue with the remaining eligible Keys/channels subject to pool identity. Ordinary channel priority changes immediately affect inherited models.

### Custom mode

A committed custom plan is an explicit sequence of `(channel_id, key_entry_id)` with tier/sequence metadata and exact scope revision. It may place a Key from any channel at any position and may split the Keys of one channel. It is not remapped by channel priority/weight changes. Candidate membership and current request eligibility remain live: disabled/removed/inaccessible entries stay visibly in saved order but cannot dispatch; newly eligible candidates absent from the saved plan appear appended after saved entries with a New marker and cannot be treated as a saved reorder until explicit save.

Within a custom plan, equal-tier candidates preserve the declared weighted-peer semantics without multiplying channel weight by the number of Keys. The persisted plan must carry enough channel-tier grouping/weight semantics to distinguish peers from sequential fallback. Candidates with strictly later priority/tier are fallback after saturation, unavailability, disable or failure. Do not interpret two equal-priority Keys from one channel as two independent channel-weight tickets. Any request-local candidate walk must be deterministic after weighted channel choice.

Changing a drag draft does not persist anything. Explicit save atomically writes custom mode plus the ordered candidate plan under the current revision. Selecting inherit explicitly removes only the custom plan for that exact scope; independent model-disable state and an independently saved inherited within-channel Key order follow their own explicit controls.

### New and stale candidates

Compare current eligible identity pairs to the saved plan. Append every missing eligible pair at the tail in stable channel-ID then allocation-ID order, mark it New, and leave saved entries untouched. Saving captures the visible complete candidate set. A temporarily disabled/ineligible existing identity stays at its saved position, visually marked unavailable/disabled; it is not confused with a newly eligible identity. An allocation whose stable ID is retired remains non-dispatchable. Reused array positions or credentials cannot inherit its stored order.

## 4. CAS, undo, reset and revision

Every mutation includes exact model, scope, and expected revision. Under a transaction, reload and lock the authoritative candidate source in deterministic `(channel_id, key_entry_id)` order (where row locking is supported, use the project's shared lock helper). Revalidate candidate identities, allocation config revisions, channel priorities/weights, eligibility-relevant model/group state, current saved mode/plan, and all relevant per-model disable/Key-order state. Recompute the complete candidate revision. A mismatch returns a conflict and writes nothing. Preview is read-only and does not lock/write the route plan.

Revision encodes unambiguous exact model/group, current candidate identities and revisions, effective inherited channel order inputs (when relevant), custom plan state, disable state, and relevant within-channel Key order. Thus a new/removed/reordered allocation, policy edit, candidate eligibility change or competing route edit invalidates stale writes. Avoid revisions based on secret credential bytes.

Undo sends the last accepted operation's exact before/after nullable/presence state and expected current revision. It restores the prior mode, candidate positions, tier data and disable rows only for the operation's scope and IDs; it does not rematerialize other candidates or restore a whole file/state snapshot. Reset requires the current revision, confirms in UI, and removes only all model routing overrides in that exact model/group scope. Reset all-groups does not touch concrete-group state; resetting one group does not touch all-groups or a sibling group. Removing/resetting order never changes the channel or Key's model catalog.

## 5. Stable Key admission and lifetime

### Pool semantics

Use the existing capacity contract from `12-03-key-capacity-accounting`:

- Channel N is the shared pool for allocations whose Key concurrency is unset/null. N=0 is unlimited.
- Explicit Key K>0 has a strict independent pool and does not consume N.
- Explicit Key K=0 is unlimited and bypasses channel N.
- Finite aggregate ceiling is `N + ΣK` for eligible pools; any eligible unlimited pool makes aggregate capacity unlimited.
- With Redis, count/lease ownership is cluster-wide; without Redis, report instance scope. No local fail-open for a finite pool when configured Redis coordination is unavailable.

### Admission sequence

For each route candidate:

1. Resolve exact active allocation ID, config revision and effective pool identity from authoritative policy.
2. Attempt atomic admission for this `(channel_id, allocation_id, pool_kind, policy_generation)` before upstream dispatch. The lease descriptor must never contain a raw credential.
3. On positive independent-Key saturation, exclude that allocation only and try the next eligible allocation, including another Key on the same channel. Shared-pool saturation blocks only inherited/shared candidates; independent pools remain candidates. Do not charge an upstream error retry for this local rejection.
4. If queued, the grant owns the slot already. Revalidate the same channel, allocation ID/revision, group/model access, route-disabled state and current pool generation before dispatch. Never call Acquire again on a valid grant. If invalid or stale, release the grant once, then select/readmit another candidate.
5. On upstream retry that selects another allocation, release the prior attempt's lease before admitting the next allocation. Never retain one Key lease and acquire another for one attempt.
6. Hold one lease through the true request lifetime: HTTP/SSE body and plugin cleanup; each Responses WS turn according to its existing selected-upstream connection contract; task submission exchange only, not remote polling; diagnostics through their request completion. Release on completion, failure, cancellation/disconnect, setup failure and revalidation rejection exactly once.

Preserve existing pin/strict affinity/bound-user/auto-group and upstream retry semantics. If a pin/affinity contract forbids alternate channels, still test eligible Keys within the permitted channel where authorization allows. A capacity rejection is not an upstream health failure and must not disable unrelated Keys or channels. Do not wrap request admission in both an existing channel-level lease and a new allocation-level lease.

## 6. Durable route metrics and TTFT ordering

Reuse the existing performance collection activation/retention behavior unless a code-level incompatibility is found; do not add an unrelated setting or make routing depend on metric availability. Add a separate additive hourly route-stat store keyed by exact model, concrete group, channel ID, stable allocation ID and hour. Aggregate attempt count, success/failure count, elapsed time and a bounded mergeable TTFT distribution. Existing `perf_metrics` model/group aggregates remain unchanged.

For each completed upstream attempt, use the actual selected allocation and attempt start/first-response/end points. Capture TTFT when the first response is observable; failures/no-first-response count toward outcome and elapsed-time stats but not TTFT sample count. The request/consume log lifecycle is irrelevant to persistence. Metric persistence is asynchronous/best effort and cannot block or fail a request. DB outage/missing new table is recorded diagnostically and ordinary relay continues.

Use a portable bounded histogram with fixed documented bucket boundaries/resolution, merged atomically per dialect using supported GORM conflict handling. Return p50/p95 as deterministic nearest-rank bucket estimates and expose sample count so empty samples differ from zero milliseconds. Do not store only sum/count and call the average p50/p95. Bound per-query model/group/route scope and time range. Windows are rolling `1h`, `24h`, `7d` and aggregate actual buckets; endpoints never read logs.

“Sort by TTFT” uses p50 from an explicitly selected window for candidates with samples; stable-sort measured candidates by latency and preserve the relative order of candidates without a sample after measured rows. It creates only a client draft. The server persists it only through the normal explicit save+CAS path; no auto-save, route change, or custom-mode switch occurs on metric query/sort alone.

## 7. API and frontend contract

Keep existing channel-priority APIs and permission behavior intact. Extend/add model-route endpoints for:

- model catalog and available concrete groups;
- exact model/group order snapshot, mode, revision, candidates, source/tier/weight, channel and Key labels/status/disable state, and New/unavailable state;
- preview/save custom route plan (preview has no writes);
- set inherit, inherited Key order, channel model-disable and Key model-disable;
- reset exact scope and nullable-state undo;
- bounded route-stat query by model/group and 1h/24h/7d window;
- batched bounded channel/shared/Key concurrency samples using existing metrics infrastructure where possible.

Use decimal strings for every `int64` allocation identifier, including nested route and concurrency DTOs. Never serialize credential values, credential refs, budget secrets, or provider settings. Server validates candidate IDs against the current exact scope; client-submitted order is not authority for eligibility. Use existing authenticated admin routes and channel read/write permission middleware. Known stale-revision failures map to a stable translatable conflict error.

Frontend layout: one search input and group dropdown; one model per full-width expandable card. Each card displays route candidates as channel+Key entries, not just channel cards. Reuse existing channel-priority reorder/keyboard/undo controls, shared components, status rendering, and channel concurrency polling/context. Add a compatible explicit option to existing shared ordering logic if needed; default behavior of the channel-priority page remains unchanged. Mount batched visible polling only for expanded route entries and preserve unknown/unlimited/stale distinctions. Group change or auth/session change cancels old requests and clears prior draft/confirmation/expanded identity so stale results never replace current routes. Keep all new text in seven locales.

## 8. Existing source anchors and integration constraints

Existing relevant behavior in the current tree (anchors for implementation review, not authorization to edit):

- Channel priority routing: `model/channel_cache.go`, `model/channel_constraint.go`, `model/ability.go`; current model/channel priority storage: `model/model_channel_priority.go`.
- Stable Key identity and selection: `model/channel_key_entry.go` (`ChannelAllocation`, `GetNextEnabledKeyFor`) and `model/channel.go` (`KeyEntryIDs`, Key selection and delete paths).
- Request selection/admission/wait/revalidation: `service/channel_select.go`, `middleware/distributor.go`, `controller/relay.go`, `service/channel_capacity.go`, `service/channel_wait.go`.
- WS and tasks have special lifetimes: `relay/responses_websocket.go`, `controller/relay.go`, `service/midjourney.go` and their task/diagnostic callers. The allocation lease must attach to the actual selected allocation at each boundary, not the channel alone.
- Performance source: `relay/common/relay_info.go` exposes first-response timing; `pkg/perf_metrics/metrics.go` records once per completed request and `model/perf_metric.go` stores model/group aggregates. Key route metrics require selected allocation identity and a separate aggregate dimension; do not mislabel existing model/group aggregates as Key measurements.
- Existing UI: `web/src/features/models/components/model-priority-section.tsx`, `model-priority-list.tsx`, `hooks/use-model-priority-order.ts`; concurrency reuse: `web/src/features/channels/hooks/use-channel-concurrency.ts`, `components/channel-concurrency-context.tsx`; drag/order helpers: `web/src/features/channels/components/channel-priority-*` and `lib/channel-priority-order.ts`.

These anchors show integration boundaries. Their present APIs do not yet constitute the Key-level route implementation; in particular channel-only candidate IDs cannot encode a split/cross-channel Key sequence.

## 9. Hosted verification gates

No local build/test/lint/format/typecheck/install/database probe. Root records exact final SHA and GitHub Actions run IDs. Changes to any database schema or behavior require real SQLite, MySQL and PostgreSQL hosted verification, fresh startup twice and latest released schema upgrade twice. Preserve the current channel-priority rows and allocations. Routing tests must cover memory-cache and DB mode, cache warm/reload, model exact/alias fallback, all-groups vs concrete groups, case-distinct exact scopes, missing new table fallback, stale CAS, tri-state undo, reset isolation and delete/retirement behavior.

Use existing test suites where suitable; avoid scattering duplicate tests across model/controller/service/UI. At minimum hosted end-to-end coverage must assert:

- stable decimal-string ID round-trip, duplicate credential/distinct allocation identity, reorder by ID after allocation reorder;
- inherit live channel priority/weight; custom freeze after explicit save; inherit reversion; same-channel Key ordering and cross-channel order;
- weighted ties do not gain extra channel weight from multiple Keys; tier fallback and local disable/saturation do not spend upstream retries;
- New candidate append/marker/save; disabled/ineligible positions and re-enable; model remains visible with no dispatchable entries;
- Key allowed group subset/inherit and model mapping/scope, bound user, pins, affinity and auto group behavior;
- shared/independent/unlimited admission, grant-without-double-acquire, stale grant release, prior lease release before alternate admission, stream/WS/task/diagnostic lifetime and exact-once release;
- durable per-route hourly stats survive log deletion and contain correct model/group/channel/Key; p50/p95 and zero-sample behavior; TTFT draft does not persist until CAS save;
- permission and auth-identity boundaries, cancellation on group/model/session switch, stale-result rejection and all locale strings;
- current channel priority APIs/UI and existing model/Key catalogs remain unchanged outside this task's explicit route view.

## 10. Rollback and missing decisions

Rollback code while retaining additive tables/rows is safe only if every router/read path falls back to the exact legacy inherited channel/Key behavior when the feature code is absent. Do not delete production policy or metric rows during rollback. An operator may reset policies through the supported exact-scope API.

Product semantics are confirmed. Remaining blockers are technical and must be resolved in source ownership review before implementation: (1) publish an allocation-level capacity target/admission API from the capacity owner that handles policy-generation transitions and queued grants without double acquisition; (2) identify the existing authoritative dispatch attempt completion hooks for every HTTP/SSE/WS/task/diagnostic path so leases and TTFT samples bind to the selected allocation; (3) define how channel weighted-peer selection coexists with a freely ordered cross-channel Key plan while preserving the required no-weight-multiplication invariant; (4) extend route priority APIs and the concurrency response with bounded allocation-ID sampling without exposing credentials; (5) choose and document mergeable histogram boundaries and existing performance-setting retention semantics. These are implementation handoff blockers, not unresolved user questions. Root must resolve them with owners and hosted proofs before source scope is opened.
