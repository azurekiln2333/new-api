# Research: channel visibility and bounded option loading

- Query: Exclude hidden channels from model-routing/display catalogs and all channel option pickers while preserving automatic relay eligibility; design a bounded/lazy `/pg/channels` contract and quantify current query scaling.
- Scope: internal
- Date: 2026-12-09

## Findings

### Hidden flag boundaries

- `model.Channel.Hidden` is defined at `model/channel.go:45`. `controller.UpdateChannelHidden` at `controller/channel.go:1867-1899` explicitly documents that the flag is management-list visibility only and does not change status, routing, forwarding, testing or billing. The implementation writes the flag and bumps `SyncTopicChannels`.
- `controller.GetChannelOptions` at `controller/channel.go:245-378` is the shared bounded picker API used by usage logs and fingerprint selectors. It currently selects `id,name,models`, counts matching rows, pages by `OFFSET`, and hydrates requested `ids` through a second query. Neither the page query (`:302-318`) nor selected-ID hydration (`:343-349`) filters `hidden`. A display-only fix belongs in this endpoint, with the same predicate in both queries.
- Existing general usage-log picker `web/src/features/usage-logs/components/common-logs-filter-bar.tsx:154-201` already uses on-open `useInfiniteQuery`, `page_size=30`, 300 ms debounce, separate selected-ID hydration, and 60 s cache. It must keep those properties; replacing it with an all-channel request would regress scale and cancellation. Fingerprint picker `web/src/features/service-status/fingerprint.tsx:444-474` uses the same bounded pattern.
- `model.GetModelChannelPriorityModels` (`model/model_channel_priority.go:188-260`) builds the routing-page model catalog from all `Ability` rows (`:191-205`) and does not join/filter `Channel.Hidden`. Add a display-only hidden-channel exclusion at this projection boundary or its channel-ID projection, while keeping abilities and relay eligibility intact.
- `model.readModelKeyRouteSnapshot` (`model/model_key_route.go:404-525`) is the console model-key-route order projection, but `modelKeyRouteCandidateChannels` (`:101-141`) is also used by runtime `ModelKeyRouteFor` (`:176-223`) and `ModelKeyRouteRemainderFor` (`:225-345`). Filtering `Hidden` inside the shared candidate helper would change relay route selection. The safe boundary is the console snapshot/item projection after candidate discovery, plus preserving persisted hidden route rows for revision/save/reset compatibility. Do not mutate `Ability`, `ModelKeyRoute`, or automatic admission data when toggling Hidden.
- `model.ListAvailableChannelModels` (`model/channel_satisfy.go:25-130`) serves `/pg/channels`. It queries enabled channels in `channelKeyEntryProjectionChunk=200` batches (`model/channel_key_entry.go:21-26`), projects active allocations in batches (`:28-78`), optionally reads channel and key budget accounts, and computes per-user/group/model eligibility. This is authoritative eligibility code and must preserve filters, allocation status, per-key mapping, unavailable evidence, budget failures, cancellation, and no-partial-success behavior. A hidden display predicate can be applied to the channel query/output without changing relay admission, but avoid using a display-only endpoint for `/pg/chat/completions`.
- `service.ListPlaygroundChannels` (`service/playground.go:11-21`) maps `group=auto` to permitted groups and passes request-path/task-plugin filters. `controller.PlaygroundChannels` (`controller/playground.go:16-43`) enforces admin + channel-read and group authorization before returning `{success:true,data:...}` with `Cache-Control: no-store`.
- Frontend `web/src/features/playground/hooks/use-playground-options.ts:75-99` eagerly fetches all `/pg/channels` whenever an authorized group is selected, even before the channel selector is opened. It then maps all returned channels to options and separately fetches `/user/models` (`:129-145`) and groups. Current behavior requires identity/role/permission/group query keys, AbortSignal, explicit stale-data masking, error/retry propagation, and selected-channel model filtering; a lazy picker must retain those contracts.

### Bounded `/pg/channels` contract

Recommended compatible contract: preserve the existing full-list response when no explicit view is supplied, and add an options mode rather than silently changing existing consumers.

`GET /pg/channels?group=<group>&view=options&page_size=<1..100>&cursor=<positive channel ID>&keyword=<trimmed>` returns:

```json
{"success":true,"data":{"items":[{"id":123,"name":"Visible channel"}],"next_cursor":98,"has_more":true}}
```

- Query channels by `status=enabled AND hidden=false` (or `hidden IS NULL OR hidden=false` for legacy rows), ordered by stable `id DESC`, with a keyset cursor (`id < cursor`). Do not use offset for this mode.
- Fetch at most 201 raw rows (the 201st is lookahead), project and examine at most the first 200, and stop after `page_size` eligible channel options. `next_cursor` is the last examined channel ID, not the last returned item or batch's last ID. Set `has_more` when unexamined batch rows remain or the lookahead exists. A zero-item page with `has_more=true` continues scanning rather than becoming a true empty catalog. Cursor must strictly decrease. A wholly denied final batch returns `has_more=false` and null cursor.
- `view=options` page size defaults to30 and caps at100. Reject malformed/repeated/negative cursor, unsupported view and invalid selected IDs with HTTP400, reusing the existing Invalid parameters message. An omitted view retains the old list array envelope; no legacy caller is forced onto the new object response.
- Return only `id,name` in the page mode; do not serialize model arrays until a selected channel is requested. Add a selected hydration mode returning one exact eligible channel with its full `models` (`view=selected&channel_id=N`), or return `null` when hidden/denied/not found. The frontend retains the numeric selected ID and shows it as unavailable when hydration returns null; it must not show a hidden label.
- The existing legacy mode may keep `models` for compatibility. A new `include_models=false` option is an alternative only if existing API consumers are audited; default must preserve current behavior.
- The endpoint must return storage/eligibility errors and cancellation, never a partial success. Current identity, role, group authorization and task/provider path filters remain in `service.ListPlaygroundChannels`.

### Query scaling and measurable baseline

For the current full `/pg/channels` path with 1 migrated allocation per channel and active budget accounting, each nonempty 200-channel chunk causes one allocation read, one channel-budget read and one key-budget read. The channel reader returns immediately on a short nonempty batch, but performs one final empty read when the channel count is an exact multiple of200. Let L=ceil(C/200), N=floor(C/200)+1. Warm activated statements are N+3L; a cold activated database adds one marker read. Source-derived counts are:

| Channels | Channel reads | Allocation reads | Budget reads (active) | Approx. total |
|---:|---:|---:|---:|---:|
| 0 | 1 | 0 | 0 | 1 |
| 1 | 1 | 1 | 2 | 4 |
| 200 | 2 | 1 | 2 | 5 |
| 201 | 2 | 2 | 4 | 8 |
| 1000 | 6 | 5 | 10 | 21 |

The `0` row assumes activation is cached true. Inactive activation is not cached and reads its marker each request, giving 1+N+L statements (C=0/1/200/201/1000 =>2/3/4/5/12). More Keys do not add allocation queries per Key: allocation projection is chunked by channel ID; they do add key-budget statements, summed as ceil(Kbatch/200) per channel batch. This is a deterministic query-shape baseline, not a latency claim. The existing test helper `controller/channel_listing_test.go:159-217` observes channel/allocation statements and rows through GORM callbacks. `controller/playground_test.go:197-390` already covers projection, authorization, failure, cancellation, cache modes and true-empty behavior.

Recommended hosted commands (no local execution during this research):

```bash
for CHANNEL_TEST_DSN in "" "$TEST_MYSQL_DSN" "$TEST_POSTGRES_DSN"; do
  TEST_CHANNEL_SQL_DSN="$CHANNEL_TEST_DSN" go test -p 1 -count=1 -v ./controller -run '^Test(PlaygroundChannelNavigation|GetChannelOptions|ChannelSearchHidden)'
done
go test -p 1 -count=1 -v ./model -run '^(TestChannelPriorityDatabaseMatrix|TestModelChannelPriorityDatabaseMatrix|TestModelKeyRouteDatabaseMatrix)$'
```

`.github/workflows/ci.yml:530-535` runs Playground projection on SQLite/MySQL/PostgreSQL; `:566-571` runs channel options; `:863-865` runs model priority. The model-key route matrix is exercised by the full model command at `:443`/`:604`, not a dedicated named step; require its three dialect subtests to pass, not skip. Existing model matrix fixtures read `TEST_MYSQL_DSN` and `TEST_POSTGRES_DSN` themselves. Add hidden shared-model, selected hidden hydration and cursor continuation cases to existing suites rather than creating scattered test files.

For measured performance, use deterministic fixtures at0/1/200/201/1000 channels, one and multiple allocations, sparse eligible items, all hidden/all denied and large model catalogs. Record before/after same-run latency, SQL statements/rows, serialized bytes and frontend request count. Keep functional bounds deterministic; report timings without flaky speed-ratio pass thresholds. Current general `/api/channel/options` uses2 statements (count+page), optional1 hydration, zero allocation queries and bounded channel rows, but each models string/array remains unbounded. Its logs/fingerprint consumers only need id/name (fingerprint loads full channel details separately at `fingerprint.tsx:515-523`); `include_models=false` can select just id/name and emit empty `models` or a documented omitted optional field while default true preserves callers/tests.

### Minimal backend implementation ownership

| Files | Responsibility |
|---|---|
| `controller/channel.go` | Same hidden predicate for options count/page/hydration; optional metadata-only projection; no management search/filter changes |
| `controller/playground.go`, `service/playground.go` | Parse explicit view/cursor/page/search/selected mode; retain authorization and legacy envelope |
| `model/channel_satisfy.go` | Bounded display eligibility page and exact selected-channel hydration using existing authoritative projection; legacy list filters Hidden too |
| `model/model_channel_priority.go` | Visible-only catalog count/groups/scopes and console-only priority items; preserve runtime indices and hidden saved overrides |
| `model/model_key_route.go` | Console-only visible item projection and revision-aware mutations without filtering shared runtime candidate helper or deleting hidden saved rows |
| Existing `controller/channel_listing_test.go`, `controller/playground_test.go`, `model/channel_priority_test.go`, `model/model_key_route_test.go` | Extend observable contracts in place; no extra backend test files |

Read/save/reset is the risky boundary: current `mutateModelKeyRouteOrder` validates full candidate count at `:621` then deletes/replaces the entire scope at `:641`; priority reset deletes the full scope at `model_channel_priority.go:740`. Merely removing hidden items from the shared snapshot would either reject visible-only saves or erase hidden overrides. Keep canonical full snapshots/runtime rows and derive visible response/visible-permutation overlay separately; do not silently redefine Reset scope without parent/user product decision. A hide/unhide change must invalidate stale visible revisions, and the update must serialize with relevant read/write locks if mutation acceptance depends on the flag. Current hidden writer is not under `channelPublicationLock`, so a once-only pre-check is insufficient for a claimed race guarantee.

### Related specs and external references

Read `.trellis/spec/backend/model-identity.md`, `.trellis/spec/backend/log-user-scopes.md`, `.trellis/spec/frontend/model-selection.md`, task PRD/design, workflow and the complete `.agents/rules/billing.md` before eligibility/budget review. This report uses repository source only; there are no external package/version recommendations or unverified public API claims.

### Cache and refresh

`UpdateChannelHidden` already bumps `SyncTopicChannels`; the frontend action currently invalidates channel list queries (`web/src/features/channels/lib/channel-actions.ts:210` and callsite around `channel-actions.tsx:265`). Usage-log and fingerprint option queries use independent query keys and 60 s stale times, so a hidden toggle can leave a hidden option visible until expiry. The mutation path should invalidate the shared option query prefixes (or use a channel-visibility generation in those query keys) in addition to management lists. Playground uses `staleTime=30s` and must clear/mask cached hidden options synchronously on hidden refresh/identity changes; server filtering remains authoritative.

## Caveats / Not Found

- No performance latency or 100000x speedup was claimed. The query table is source-derived and must be replaced/extended by hosted Actions timing/query/response-byte evidence on a deterministic dataset.
- Hidden is explicitly display-only in existing product contracts. Filtering automatic relay `Ability` rows, `ModelKeyRoute` runtime candidates, or billing/admission state would violate the current behavior contract.
- Selected hidden IDs are not deleted from persisted log filters or playground config. Keep the numeric ID, suppress the hidden label, and show an unavailable state where the current UI supports it.
- The model-priority catalog currently aggregates abilities without a channel join; implementation must choose a projection-level join/filter and preserve priority revisions and persisted override scopes for hidden channels.
- General logs already have bounded search and hydration; the main endpoint risk is hidden predicate symmetry between page and selected hydration, not an N+1 query.
