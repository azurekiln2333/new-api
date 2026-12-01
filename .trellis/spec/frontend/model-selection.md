# Model selector ordering

## Ranking viewer labels and privileged chart cache

`GET /api/rankings/model-usage` projects names on the server through
`model.BuildUserRankingView`. ADMIN and ROOT see full current names, a signed-in
ordinary user sees their own full name and partial names for others, and an
anonymous viewer sees `***`. Partial masking operates on Unicode code points:
one becomes `*`, two become first + `***`, and three or more become first +
`***` + last. Missing non-self names stay `***`; masked rows omit `user_id`.
Resolve names once for the bounded top-20 leaderboard, never fetch a full user
catalog or return hidden real-name metadata. Responses remain no-store.

The separate administrator dashboard user chart requires live ADMIN-or-higher
authorization. Its query key is `['dashboard', 'user-quota', timeRange, userId,
role]`, its API consumes AbortSignal, and it immediately hides cached chart data
after demotion/logout. A disabled query alone is insufficient because cached
results can remain available.

Existing instance-resource/router ranking tests cover role/self/anonymous,
Unicode masks and omitted IDs. Existing model-usage-drawer and dashboard chart
tests cover identity/role cache isolation and cancellation. Prefix QueryCache
lookups must explicitly pass `exact: false`; full-key lookups use `exact: true`.
Do not remask names in the frontend or infer administrative capability from a
chosen row filter.

Ranking interaction acceptance mounts the real Rankings page and opens the
shared drawer through leaderboard, rising and falling model entries. Assert
the exact model-name dialog title, server model/period parameters and unchanged
route location. Decorative vendor icons inside that title must be aria-hidden,
including the missing-vendor question-mark fallback. Viewer, model and
period switches must abort the previous API signal and ignore its late result.
For node-resource polling, drive the real query observer across 29,999 ms then
30,000 ms and inspect both the card and an already-open detail. A manual refetch
does not establish polling behavior; fake only interval timers and restore them
after the test so user-event and query assertions retain their normal lifecycle.

## Model option order

`ModelGroupSelector` sorts a copy of model options by display name before
filtering. Use `Intl.Collator('en', { numeric: true, sensitivity: 'base' })`
and compare raw model IDs lexically when names collate equally. Fixed valid
locale makes the order deterministic across interface languages. The
standalone `ModelSelector` preserves category order and sorts each newly
allocated category list with the same comparator.

The shared `@/lib/model-options` exports `compareModelOptions({ label, value },
{ label, value })` and `compareModelNames(string, string)`. Model callers reuse
these helpers; generic selectors preserve their existing ordering by default.
`MultiSelect.compareOptions` is opt-in and sorts a fresh candidate list after
merging offered and selected-only values. Missing labels fall back to the raw ID.
Selected chips and emitted values keep controlled selection order; a create
candidate remains last. API-key model limits opt in, while group and Auto options
keep their business order. CC Switch sorts copied model lists and retains a valid
selection when the catalog refreshes.

The visible API-key row import button invokes the same explicit `resolveRealKey`
and CC Switch dialog path as the menu action. Rendering/hover never reveals a key;
pending reveal disables repeated activation. Credentials remain out of DOM and
browser storage; the existing external URI is constructed only by explicit dialog
submission. Provider identity changes must invalidate an older reveal result.

Never sort caller-owned arrays in place or change the selected model as a
side effect of display sorting. Desktop popover and mobile drawer use the
same sorted data. `model-group-selector/__tests__/sorting.test.tsx` covers
numeric names, equivalent names with distinct IDs, filtering, immutable
inputs and preserved selection in both viewport modes. The existing MultiSelect,
API-key limits/listing and CC Switch suites also cover selected-only values,
unchanged chip/payload order, default generic order, explicit reveal, stale results
and failure states. Future channel/group navigation must retain these invariants.

Mounted-query regressions must await the observable option list after
`QueryClient.setQueryData`: observer notifications are scheduled, so a synchronous
`act` around the cache mutation does not guarantee updated props have rendered.
Use `waitFor` with the complete expected list; retain source-array, chip and saved
payload assertions rather than accepting the stale subset.

For the API-key group picker, select options inside the popup identified by the
live trigger's `aria-controls`. Await the user click and removal of that captured
popup before opening another picker. A closed Base UI popover can remain mounted
until its animation Promise completes; document-wide command-item queries can
invoke a departing picker's handler. Preserve exact group transitions, selected
order and submitted payload assertions rather than waiting for a wrong selection.
For `getByRole`, a string `name` already matches the exact accessible name;
`exact` is not a supported role-query option. Do not copy it from `getByText`.

Request-plugin model scope opts into the same display comparator, including saved
values absent from the offered catalog. Model-value autocomplete and matched
pricing-model choices sort newly allocated suggestions only. Empty model scope
continues to mean All models; an unfinished blank `modelValues` row is omitted by
the existing parser and produces `{}`, not an empty named map. Sorting must not
reorder model-value rows, emitted config, selected chips or dirty-pricing dialogs.

In forms with both group and model pickers, scope chip assertions to each
picker's own `combobox-chips` ancestor. A dialog-wide chip count cannot identify
which selection was preserved. Before a real Save click, an unresolved submit
regression may assert selected scope radios, exact group/model chips, displayed
configuration, visible errors and the associated native form's validity. Keep
the exactly-once callback and full ordered payload assertion; diagnostic
assertions do not establish the failure's cause or prove it fixed. Compare the
complete optional saved config object instead of dereferencing an optional map
or adding a non-null assertion solely to satisfy TypeScript.

For the installed Base UI multiple combobox, selecting a filtered option can
close the popup automatically. Do not send an unconditional Escape afterward:
Escape with the popup unmounted clears the selected values. Observe the live
input's `aria-expanded` state and exact chips instead. An Escape used to dismiss
an already-open, unfiltered list has a different path; preserve it when the test
establishes that state. Require the current input's chip container to exist
rather than turning a missing container into an empty list.

Channel, per-group and per-Key model limits opt into `compareModelOptions` on the
existing `MultiSelect`. Tag model choices and both mapping autocomplete fields
sort newly mapped candidates only. Preserve channel catalogs, selected chips,
group order, mapping row/JSON order and saved allowlists. Per-Key All models and
explicit empty deny-all remain distinct; sorting must not change stable Key
identity/revision or discovery preview/apply guards. Existing channel
configuration, per-Key scope and mapping suites assert display order alongside
unchanged payload order and frozen input arrays.

Both ordinary and floating channel mapping editors offer the site model catalog
for the requested ID and the channel catalog plus fetched upstream IDs for the
upstream ID. Per-Key mapping uses the same source distinction. Suggestions never
remove saved custom IDs or reorder mapping rules. Model chips copy through the
shared MultiSelect clipboard behavior; the separate mapping hint opens the
matching rule and honors the parent's disabled state.

The Multi-Key manager bounds its height and gives the Key table its own scrolling
region, with actions and pagination reachable. Model scope and mapping editors
likewise scroll their content while keeping Save/Cancel available. Clear all in
the model editor creates an explicit empty allowlist, not All models. Opening a
mapping hint preserves unsaved scope; after saving the mapping, the scope editor
uses the returned allocation revision without remounting or discarding its draft.

Allocation remarks use the stable Key ID and expected revision. A successful
response must match that ID and advance the revision before updating the table.
The field preserves whitespace, accepts at most 255 Unicode code points, rejects
NUL, and supports explicit empty-string clearing. Cancel leaves the saved remark
unchanged. Channel/identity changes invalidate pending writes so late responses
cannot replace another editor's state. Render remarks as escaped text, never as
HTML. Tests belong in the existing Multi-Key manager and scope suites, alongside
shared MultiSelect hint and channel configuration tests.

## Channel editor fresh detail and catalog reads

### 1. Scope / Trigger

Apply when opening or reopening channel editing, replacing the target channel,
or changing the current account, role or relevant permission while it is open.

### 2. Signatures

`getChannel(id, signal?)` and `getAllModels(signal?)` consume the query's
AbortSignal while preserving their existing response envelopes.

### 3. Contracts

Each editor opening has its own detail-read generation. Only a successful fresh
response matching the current channel ID can initialize that opening; cached
detail from a previous opening is insufficient. Site model queries include live
identity, role and permission inputs and mask unavailable cached suggestions.
Request-ID suggestions come from the site catalog; upstream-ID suggestions come
from channel/fetched upstream models. Preserve custom values and unsaved drafts.

### 4. Validation & Error Matrix

Pending, failed or mismatched fresh detail blocks Update. Show the shared
loading/error/Retry UI. Retry after initialization preserves edits. Recheck the
current target and read state after an asynchronous confirmation. Closing or
replacing the editor aborts its HTTP read, including deduplicated requests.

### 5. Good / Base / Bad Cases

Good: reopen a channel and initialize from its newly completed read. Base: a
failed catalog read retains custom mapping drafts while offering Retry. Bad:
cached detail initializes the form before the new opening's read succeeds.

### 6. Tests Required

Extend `channel-configuration.test.tsx` with deferred fresh/cached/error/mismatched
reads, reopen and target changes, identity/permission changes, preserved drafts,
and real API cancellation/deduplication through a controlled Axios adapter.

### 7. Wrong vs Correct

Wrong: submit cached channel detail while a fresh read is pending. Correct:
require a matching response for the current opening and recheck before writing.

## Playground channel visibility

### 1. Scope / Trigger

Apply to Playground channel/group/model navigation, account or privilege changes,
and pending or failed metadata reads. A successful empty catalog and a failed
eligibility query have different UI and server contracts.

### 2. Signatures

`GET /pg/channels?group=...` returns `{success:true,data:[{id,name,models}]}`.
`service.ListPlaygroundChannels(ctx, userID, userGroup, group)` delegates to
`model.ListAvailableChannelModels(ctx, groups, userID, filters)` and returns an
error when authoritative eligibility cannot be read. The frontend
`getPlaygroundChannels(group, signal)` validates the success envelope and array.

### 3. Contracts

`canSelectPlaygroundChannel(user)` requires both the administrator role and
`channel.read`; custom permissions alone never expose manual channels. Reuse
that predicate in the options hook and the config state owner. Query keys
include identity, role, permission result and group, and consume the query's
abort signal. A disabled query can retain cached data, so mask returned options
explicitly and never derive ordinary-user UI from that cache.

Pins are ephemeral and excluded from persisted config. Clear them synchronously
on identity or privilege changes, before rendering a selector or constructing a
request; reject ordinary-user pin assignment. An invalid pin belonging to the
same authorized administrator remains visibly unavailable rather than silently
changing their chosen routing. The server independently rejects ordinary-user
list/pin requests and checks group/model/key eligibility for administrators.

Use the same request-path and empty task-plugin identity filters as actual
`/pg/chat/completions` dispatch. A task-only plugin is not a chat candidate;
provider-plugin routes must serve the selected path and model. Project enabled
channels from authoritative allocation rows with the current user/group,
allocation status, model scope, model-unavailability evidence and budgets.
Keyset channel pages and SQL ID batches are limited to 200; this does not imply
a bounded total response or measured latency. Return only `id`, `name`, and
eligible public model IDs. Propagate request cancellation and database failures;
never return a partially accumulated success after a read failure.

The options hook carries pending/error/retry state through the input controls to
`ModelGroupSelector`, which reuses `LoadingState` and `ErrorState`. An explicit
pin stays selected and blocks Send while its catalog is unavailable; Retry
refetches that source and never silently falls back to Groups. Render model and
group options from the current query/source synchronously. Effect-only clearing
of a previous account's independently stored model array leaks one committed
render. Model/group queries also include live identity/role/permission inputs
and consume AbortSignal; never use previous-identity placeholder data.

When integrating per-Key mapping, resolve the upstream model inside the Key
loop with `RoutingUpstreamModelNameForKey(i, name)` before checking that Key's
unavailability evidence. A channel-level target cannot describe distinct Key
overrides. Preserve the public alias in the response.

### 4. Validation & Error Matrix

| Situation | Required behavior |
| --- | --- |
| All candidates authoritatively denied | Success with `data: []`; show empty state |
| Activation/channel/allocation/budget read fails | Error with no partial catalog; show Retry |
| Channel query is pending | Show loading state, not empty-state copy |
| Current identity/source changes before replacement data arrives | Hide prior channel/model/group options in every committed render |
| Task-only plugin or provider route does not serve chat/model | Exclude it just as dispatch does |
| Explicit pin is unavailable | Keep the pin unavailable and block Send; no automatic routing fallback |

### 5. Good / Base / Bad Cases

Good: a user-bound Key exposes its public model alias only when that same Key is
eligible. Base: a valid empty group returns an empty catalog. Bad: a budget SQL
failure becomes `[]`, or an old pinned model remains visible during an account
switch because a state-copy effect has not run.

### 6. Tests Required

The existing playground options/state suites cover cached-channel hiding,
custom grants, account switches, demotion, no pin resurrection and omission
from the built request. `TestPlaygroundChannelNavigationAuthorizationAndRouting`
covers forged list/pin requests and metadata-free denials.

Run `^TestPlaygroundChannelNavigation(AuthorizationAndRouting|Projection)$`
under real SQLite, MySQL and PostgreSQL using `TEST_CHANNEL_SQL_DSN` (empty uses
the isolated SQLite fixture). Projection cases cover authoritative allocation
state, own-bound groups, empty allowlists, budgets, unavailable models, exact
paths, task/provider route parity, cache modes, read failures and cancellation.
When per-Key mapping is merged, add distinct Key targets with unavailability on
only one target. Frontend regressions use a real state/selector harness with
deferred replacement model/group data and inspect every committed render for
prior model labels; also cover pending/error/Retry/true-empty and late responses.

### 7. Wrong vs Correct

Wrong: `availableModels ?? previousModels` or `failedQuery.data ?? []` hides the
source transition. Correct: derive visible options from the current source and
display loading, error/retry, or verified empty according to its actual state.

## Fingerprint and group model sources

### 1. Scope / Trigger

Apply when showing diagnostic model choices or changing account, role, channel or
group while a model selector remains mounted.

### 2. Signatures

Use the shared `ModelSelector` for the administrator fingerprint page. Candidates
come from the selected channel's configured model IDs. Ordinary Playground models
come from `/api/user/models?group=...` and eligible groups from
`/api/user/self/groups`; do not fetch administrator channels to derive them.

### 3. Contracts

Fingerprint controls, channel metadata and polling require current administrator
authorization. A route-entry check alone cannot protect cached data after demotion
or account changes. Key queries by the authorized identity and explicitly mask
cached results when access is lost; stop protected polling and clear stale selections.
Keep stateful fingerprint controls behind a live authorization boundary keyed by
account identity and permissions. Unmounting the previous identity must discard its
selected channel/model, job and late mutation results. Query cancellation must
consume the supplied AbortSignal.
Channel management list and search query functions likewise pass that signal to
`getChannels(params, signal)` and `searchChannels(params, signal)`, so navigating
away or replacing a query cancels the obsolete HTTP work. Fingerprint channel
options use the bounded options endpoint with selected-ID hydration, debounce
typing, and validate `success` before treating a response as a list. A business
error must expose retry through the shared error component, not appear empty.
Deduplicate candidate IDs without changing aliases. A selected model must remain in
the current source before Start is enabled or a request is built.

`supported_endpoints` describes upstream capabilities, not client protocols. Preserve
all valid combinations in the channel editor. Messages-only still accepts Chat and
HTTP Responses diagnostic clients through conversion; compact requires Responses.
Diagnostic key selection must honor `scope_mode`: an explicitly empty `allowlist`
serves no model. Selecting a specific Key filters the visible/testable model list
to that Key's scope. Reset hidden selections and pagination when switching Keys;
never silently send an explicit-Key test through a different Key. Automatic
selection remains available as its own explicit mode. The channel-test dialog
defaults to streaming on open, still prohibits it on unsupported endpoints, and
uses one model-list scroll region rather than nested dialog/body/list scrollers.
Keep explicit selection tied to a stable allocation ID and configuration revision,
not only its mutable array position. Send that identity to the manual test API;
reject an unavailable or revised allocation before dispatch and after capacity
admission. Existing index-only clients remain compatible. Clear or scope diagnostic
results when changing Keys so overlapping model names cannot reuse another Key's
failure or drive Delete failed models from stale results.

Per-Key upstream discovery is read-only. Its editor can select newly discovered
models outside the current channel catalog, then explicitly Save. The server
validates Key identity/revision and additively merges the selected allowlist into
the existing channel catalog in the same write as the Key scope. Preserve manual
models, other Keys and existing ordering; an empty allowlist remains deny-all and
never shrinks the catalog. Consume the successful response's authoritative
`channel_models` so reopening the editor sees the committed options. Never replace
this operation with an implicit all-Key fetch or a second channel update.
Invalidate in-flight discovery generations when the editor unmounts or its channel,
Key ID/index or revision changes. Guard success, rejection, conflict callbacks and
loading cleanup; an obsolete conflict must never reload the previous channel into
the current manager.

Multi-Key scope editing opens a bounded child business `Dialog`. Reuse
`ScrollArea` for the selected/discovered model content while keeping Save/Cancel
outside its viewport. The manager and mapping dialog use a definite viewport
height with a shrinkable body; an unbounded `shrink-0` editor must not consume the
key table and pagination space. Mapping rows scroll independently of their
Save/Cancel/Restore actions.

The shared `ModelMappingEditor` receives separate candidate sources: request
model IDs come from `getAllModels` (`/api/channel/models`), and upstream model IDs
come from the current channel catalog. A Key allowlist is a routing constraint,
not the upstream candidate catalog. Keep saved/custom IDs unchanged and editable.
Catalog loading/failure uses the shared pending/error/retry UI, with query identity
scoped to the current account, role and sensitive permission.

### 4. Validation & Error Matrix

| Transition | Required behavior |
| --- | --- |
| Administrator changes channel | Keep only a model valid for the new channel |
| Ordinary user changes group | Fetch authorized group models; clear invalid selection |
| Administrator loses privilege or identity changes | Hide cached channel metadata, stop protected queries/polling |
| Messages-only OpenAI channel | Offer supported converted client protocols |
| Ordinary user forges a channel/fingerprint request | Server independently denies access |

### 5. Good / Base / Bad Cases

Good: channel aliases appear unchanged in a searchable model dropdown. Base: group
selection retains user/token restrictions. Bad: a disabled query still exposes an
old administrator's cached channel list.

### 6. Tests Required

Extend the existing fingerprint, Playground options/state, channel-configuration
and channel-test-dialog suites for source changes, invalid selections, demotion,
cached data masking and capability combinations. Real router tests must exercise
sessions, scoped PATs and model tokens; injected role context is only handler evidence.
The existing Multi-Key manager suite covers separate request/upstream options,
preserved custom mappings, scroll ownership outside action buttons, and exact
stable-ID/revision saves of large model selections. Hosted visual/layout checking
is still needed to establish actual viewport fit; DOM ownership alone is not a
pixel-layout result.

### 7. Wrong vs Correct

Wrong: treat a hidden page link or disabled query as authorization. Correct: gate
current rendering and requests, mask cached results, and retain server route checks.

## Group level and manual visibility settings

### 1. Scope / Trigger

Apply when editing group levels, manual grants or visibility previews, including
settings that arrive after an editor has mounted.

### 2. Signatures

`service.ResolveUserUsableGroups(userGroup, manual, specialSettings, levels)` is
shared by runtime permission checks and administrator `POST /api/group/preview`.
`GroupLevels` stores group names mapped to integers; `UserUsableGroups` stores
global grants; `GroupSpecialUsableGroup` stores per-user-group additions/removals.

### 3. Contracts

Larger numbers mean higher levels: 0 < 1 < 2 < 3 < 4. A ranked group inherits
existing ranked groups at or below its level. Global grants remain additive;
setting levels never deletes stored manual configuration. Explicit `+:`/plain
additions apply after inheritance, then `-:` removals win over both inherited
and explicit additions. The existing mandatory own-user-group grant remains.
Preview must resolve the current drafts through the same server resolver.

Manual editors must synchronize genuinely new incoming settings. A parent echo
of an editor's own serialized draft must preserve local row identities and
unfinished rows. Keep the manual controls discoverable next to level controls.
The parent group form must compare normalized saved group values before resetting;
refetching equal group settings after saving an unrelated option such as levels
must not discard unsaved visibility changes merely because object identity changed.

### 4. Validation & Error Matrix

| Situation | Required behavior |
| --- | --- |
| Lower-level user and higher-level target | No inheritance; an explicit grant may still allow it |
| Explicitly hidden inherited target | Hidden, except the mandatory own-user-group rule |
| All targets globally granted | Preview includes them; explain global grants instead of erasing them |
| Settings arrive after mounting | Existing manual rules appear without overwriting their values |
| Invalid level draft | Reject save/preview; retain the previous permission settings |

### 5. Good / Base / Bad Cases

Good: a level-2 user inherits levels 0–2, while a manual hide removes a target.
Base: an unranked group keeps manual behavior. Bad: hiding first and inheriting
afterward silently restores the forbidden target.

### 6. Tests Required

Extend `service/group_auto_groups_test.go` for numeric ordering, explicit grants,
hide precedence, conflicting add/hide entries and the mandatory own group. Extend
the existing frontend group settings suite for delayed props, local draft echoes,
manual-control visibility and preview payload preservation.

### 7. Wrong vs Correct

Wrong: initialize editable rules from props once and later serialize that stale
empty list. Correct: reconcile external settings changes while preserving local
edits when the parent merely echoes the same serialized draft.
