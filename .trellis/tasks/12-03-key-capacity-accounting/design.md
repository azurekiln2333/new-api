# Key identity, access, independent capacity and cost accounting

Status: design draft, 2026-12-03. This task remains **planning**. No production
implementation is authorized until root reviews this document and releases the
ownership in `implement.md`. All paths are relative to
`E:/MyNewProjects/My2KProjects/new-api`.

## 1. Confirmed rules and review decisions

Confirmed by the user through root:

- Channel concurrency 0 is unlimited. Updated 2026-12-04: only absent/null Key
  concurrency inherits the shared channel pool. Explicit Key 0 is unlimited and
  bypasses the channel cap. A positive Key limit creates its own strict pool and does not
  consume that shared pool. Shared channel 3 plus one independent Key 3 can run
  six attempts when eligible Keys exist in both pools. A channel containing only
  that independent Key can run three, not six. Shared channel 0 plus Key 3 has an
  unlimited shared pool and a strict Key pool of three.
- Key cost ratio changes channel/Key cost budgets only. Wallet, subscription,
  API-token debit, user pricing expressions and usage facts retain their existing
  meaning. Missing ratio means 1; explicit 0 is a valid free-cost configuration.
- Name is separate from Remark. Key mapping is independently editable as a full
  map; clearing it explicitly means no mapping. Existing mapping inheritance and
  overlay behavior must survive upgrade.

Root adopted D1-D3 and the coordinator scope below on 2026-12-03 as compatibility
decisions within the authorized feature. D4 follows the requested stable Key
identity and existing allocation model:

| ID | Adopted rule | Evidence / consequence |
| --- | --- | --- |
| D1 | Cost base is the final charge already supplied to the existing budget ledger, multiplied by the frozen Key ratio. This includes all fees already attributed to the attempt. Channel `UsedQuota`, user logs and usage reports retain user-charge semantics; budget views are the cost view. | `service/billing.go:99`, `service/budget_attempt.go:304`, `service/task_billing.go:104,422,516`. There is no independent upstream invoice price. A pre-group supplier-cost base is a different feature. |
| D2 | Public Key empty Groups inherits channel groups; nonempty Groups must be a channel-group subset and restrict both public and bound Keys. Empty Groups on existing bound Keys retains their existing binding grant. No new group selection expands an existing grant. | `model/channel_cache.go:83`, `model/channel_budget.go:450`, `model/channel_key_entry.go:871` explicitly permit bound-user access outside channel groups. Applying channel membership to every historical bound Key would tighten existing authorization. |
| D3 | Save cost-ratio configuration with the ledger off, but show that cost accounting is inactive. Cost holds and totals start only under the existing durable ledger activation. Do not activate accounting automatically. | `service/budget_attempt.go:172`, `model/channel_budget_activation.go:104`. Existing activation requires drained old nodes and batching disabled; Realtime remains refused while the ledger is active. |
| D4 | Stable allocation identity is the capacity identity. Duplicate credential strings retain separate pools, matching their existing independent bindings and budgets. | `model/channel_key_entry.go:81`. If the user intends a shared upstream-account cap across duplicates, a separate account identity and migration are required. |

The D1 base does not claim to measure an upstream invoice. It preserves the
historical amount at ratio 1. No unresolved product question remains from these
four choices. Do not ask the user to approve them again. The technical design
handoff and file-ownership release remain root's responsibility.

## 2. One authoritative Key policy

Extend `model.ChannelKeyEntry` once; do not create parallel index-based settings.
Proposed API fields and storage semantics:

| Field | Contract |
| --- | --- |
| `name` | Optional independent display name; empty is allowed. UTF-8, no NUL, at most 255 Unicode characters, matching existing Remark portability constraints. No uniqueness claim. |
| `groups` | JSON array backed by portable TEXT. Empty inherits the reviewed legacy access behavior. Nonempty names are normalized, unique, validated against the channel's saved groups and sorted for stable comparison. |
| `model_mapping_mode` | `inherit`, `overlay`, `replace`. Missing legacy mode derives `inherit` for empty map and `overlay` for a nonempty map. Unknown values fail closed. |
| `model_mapping` | Existing bounded JSON map storage. In `replace`, an empty string/object is an explicit empty map and never restores inheritance. Existing source/target bounds and cycle validation apply to the effective map. |
| `max_concurrent_requests` | Nullable integer 0..`dto.MaxChannelConcurrentRequests`; null selects the inherited shared pool, explicit 0 selects an independent unlimited Key, positive values select independent strict Key caps. Omission in a mutation preserves the existing value; explicit null resets inheritance. Existing rows migrate to null, never explicit 0. |
| `cost_ratio` | Nullable finite nonnegative number; null/missing means 1, explicit 0 remains distinguishable. Reject negative, NaN, infinity and unrepresentable input. Arithmetic uses checked quota helpers; never `PriceData.OtherRatios`. |

The allocation row and its `ConfigRevision` are authoritative. Extend
`persistKeyEntries`' explicit selected columns, `applyKeyEntryProjection`,
`syncKeyEntryAttributesFromProjection`, legacy reconciliation, single-key copies,
channel cloning, credential filtering/remapping and management snapshots.
Existing IDs, binding, protocol, scope mode, Remark, retired rows and budget
history must survive. Prefer one typed ID-keyed policy projection on Channel to
five independently maintained maps. Consumers receive a resolved policy tied to
the same stable ID/revision selected for the request.

All policy writes use `MutateChannelKeyEntries` with positive `key_entry_id` and
`expected_rev`; list operations retain `expected_revision`. Extend the existing
manage action with a `set_key_policy` patch for name/groups/concurrency/cost ratio,
and extend `set_key_model_mapping` with an explicit mode. Omitted patch fields
remain unchanged; explicit `cost_ratio:null` resets to 1. A rejects malformed or
empty patches. New mapping editor saves always send mode `replace`; legacy
clients omitting the mode retain the existing overlay/clear-to-inherit contract.
An explicit inherit action can remain available and must be distinct from Clear.

The authoritative single-key management path must accept these actions for all
applicable channel types. Preserve existing route permission, PAT sensitivity,
master forwarding, revision conflicts and transaction-enqueued audit. Audit only
safe policy metadata, never credentials. Name/groups/mapping/concurrency writes
must not become dependent on budget-ledger activation. Apply D3 to cost config.

Dedup equivalence includes all new effective restrictions, mapping mode/map,
name, Remark and cost ratio. Preview/apply must reject stale policy. Active
capacity leases, queued grants, cost reservations and unfinished tasks must
prevent merging an allocation; retiring/deleting an entry retains outstanding
owner records for release and retained accounting for late settlement.

## 3. Mapping and access resolution

Mapping resolver remains one model-layer implementation consumed by routing and
the dispatcher. `inherit` reads the current channel map. `overlay` merges legacy
Key sources over it. `replace` uses only the saved Key map. Detect cycles against
the map actually used. Do not validate a replacement using inherited edges.

The editor shows the full effective map as the initial draft. Copy channel JSON
copies that snapshot into the draft; saving makes it `replace`. Clearing the
draft and saving also uses `replace`. Opening/canceling does not rewrite a legacy
record. Changing the channel map later changes inherit/overlay records but not a
saved replacement. Preview, model visibility, model-discovery scope and actual
dispatch must use the same resolver, including single-key channels.

Under D2, one predicate checks `(entry, selected routing group, user, model)`.
Public eligibility is channel groups intersected with explicit Key groups and
channel GroupModels, Key model scope, ownership/status and existing constraints.
Configured Key groups are an additional restriction on bound Keys; they do not
change the user's billing group. Current bound-Key empty-group grants remain as
documented unless root approves the authorization-tightening alternative.

When channel groups shrink, effective Key access is intersected immediately;
stale stored names never widen access. Do not silently erase a nonempty list and
turn it into inheritance. Save validation rejects newly submitted out-of-channel
groups. Channel group edits must rebuild current abilities/cache with this rule.

Use one per-group public-model derivation in SQL abilities and in-memory cache.
Update `channelAbilities`, `InitChannelCache`, incremental publication,
`ChannelSatisfiesFilters`, bound-user selection, both model-list endpoints,
normal selection, pins, auto-group fallback, retries, tasks, WebSocket reuse and
queued-grant/ledger revalidation. Key temporary enable status retains existing
ability semantics. A miss is a local candidate rejection; never disable a
healthy channel or silently fall back to an unauthorized Key.

## 4. Capacity identity, leases and waiting

### Pool rule

Resolve a capacity target after selecting an allocation and before upstream
dispatch. It carries channel ID, stable allocation ID/revision, current policy
generation, pool kind (`shared`/`key`), and effective limit. The allocation ID is
never a raw credential, current array position or config revision. Reordering or
editing a Name cannot create a fresh capacity bucket.

For settled policy, shared occupancy counts only attempts on inherited Keys;
independent occupancy counts that allocation's active attempts. Channel total is
the sum of all live attempts, including diagnostics. Finite total capacity is the
shared capacity plus independent capacities only for pools with eligible Keys;
an eligible unlimited shared pool or explicit unlimited Key makes the total unlimited. A routing-specific
request can use fewer pools than a channel-wide display shows.

### Atomic admission and configuration changes

Retain the existing expiring owner-token lease, Redis server time, owner-specific
renew/release, cancellation before slot reallocation, and once-only cleanup.
Acquire and queued grant use the same atomic admission primitive. With Redis
configured, a finite-pool coordinator failure refuses admission; no local
fallback. Without Redis, limits are instance-scoped and the API says so. Strict
cross-node enforcement requires all serving nodes to use the shared coordinator.
Unlimited shared-pool and explicit unlimited-Key telemetry remain best effort;
neither can reject an unlimited request solely because telemetry failed.

Count every Key's live owners even while it uses the shared pool. A revision
change must never reset these counters. The reviewed implementation must handle
shared-to-independent, independent-to-shared, explicit-unlimited-to-finite and cap reduction while old owners
exist: admitted work finishes; new work waits until the applicable count is below
the new cap. Old unlimited telemetry loss must not be interpreted as zero when a
finite policy is installed. Block finite admission until active ownership is
proven or those owners have drained.

C must publish a bounded policy-update/owner-index algorithm before editing.
Use a monotonic per-channel capacity-policy generation, updated in the same SQL
transaction as membership/cap changes, to fence stale cache snapshots and queue
grants. Its storage addition and all channel/Key mutation touch points belong to
A. The coordinator must not overwrite a newer policy with an older request.
Policy changes must account for still-active owners across pool transitions;
either atomically reindex with a proved bound or pause new grants during bounded
reconciliation. Do not scan an unbounded set inside Redis Lua, key counters by
revision, or claim a SQL/Redis dual write is atomic. Restart/lost-state recovery
must not recreate a finite pool while an uncounted old request can continue.

All owner/queue keys touched by one atomic script must be compatible with the
deployed Redis topology. Preserve existing supported topology; do not advertise
Redis Cluster sharding support without a same-slot/script proof.

### Selection and queue

On an independent Key saturation, exclude that entry and try another eligible
Key of the same channel before excluding the channel. On shared saturation,
other inherited Keys share the same blocker, but independent Keys remain
candidates. Candidate traversal does not spend the upstream error retry budget.
Pins/strict affinity retain their authorized channel/Key boundaries.

Queue candidates/grants include allocation and pool identity; deduplicating only
by channel ID is wrong. Preserve one request owner, one original deadline and
existing user/global queue limits. Bound request candidate entries and batching;
never multiply the old 256-channel bound by an unbounded Key count. Queue grants
already own their slot and are not reacquired. Before dispatch, reload identity,
revision, access and current capacity policy; release a raced invalid grant.
Busy backoff/probes for a recognized Key concurrency refusal must not exclude
unrelated independent pools. Generic 429/quota errors keep their current policy.

### Entry points and lifetime

- HTTP/stream relay: count from admission through upstream body/plugin cleanup.
- Responses WebSocket: count the selected upstream connection through close;
  every reused turn revalidates the locked allocation and current access.
- Task submission: count the submission exchange only; background polling and
  accepted remote jobs do not hold generation slots.
- Legacy Midjourney and fixed task paths: use the same selected allocation.
- Channel tests, balance, model discovery, Codex usage, inference, ratio sync,
  Gemini/Ollama management: choose the actual saved Key before admission and
  revalidate it after waiting. Unsaved previews stay uncounted; a real saved ID
  must not become an uncounted preview. Do not hold an outer shared lease and an
  inner Key lease for the same operation.

## 5. Independent cost accounting

This section uses the adopted D1 and D3 rules. Let `U` be the cumulative
nonnegative user charge already computed by the existing billing path, `r` the
frozen cost ratio, and `C(U,r)` the checked rounded cost in quota units. Proposed
rounding is the existing centralized half-away-from-zero quota rounding after a
decimal product. Apply `C` to cumulative totals, then subtract previous cost:
`costDelta = C(newUserTotal,r) - previousCostTotal`. Never round each incremental
delta separately, multiply a rounded prior cost, or modify upstream usage facts.

The same cost total contributes once to the channel account and once to the
selected allocation account. This is two scope projections, not two charges.
Example: user charge 100, r=0.5 -> wallet/token/subscription and user reports stay
100; channel cost=50 and Key cost=50. r=0 -> both cost totals zero while user charge
remains 100. A refund of that whole operation reverses precisely the recorded 50.

### Frozen state and storage

Add a typed credential-free cost snapshot with schema version, channel ID,
allocation ID/revision and effective ratio, separate from PriceData and
TaskBillingContext's user pricing. Freeze it from the authoritative allocation
when the attempt reservation is created; freeze the same snapshot into durable
task private data at the accepted submission transaction. A later ratio edit,
reorder, Key deletion, channel deletion or polling-node restart must not change
that task's cost. Task/hold snapshot mismatch is a conflict, not an opportunity
to reread today's settings.

Keep existing budget-account/item `reserved_quota`, `settled_quota`, period and
lifetime amounts as cost amounts. Add explicit user-base amounts on the
reservation (`reserved_user_quota`, `settled_user_quota`, `desired_user_quota`)
alongside the snapshot/version. Existing reservation `desired_quota` becomes
the independently persisted cost target. User-base and cost fields must remain
distinguishable in names and comments; do not replace a wallet delta with cost.

Version-0 legacy rows/snapshots mean effective ratio 1 and derive the user base
from their existing quota fields. New version-1 rows store both bases and costs,
including explicit zero ratio/zero cost. Migration never rescales historical
balances or invents an old ratio from current Key config. Old accepted tasks and
pending reservations retain legacy ratio 1 through completion/refund. Activation
and recovery must recognize version-0 pending desired settlements. No blanket
backfill of missing fields from a newer task/key is allowed.

### Reservation and dispatch

The validated user estimate stays in the BillingSession. Derive a separate cost
estimate with the frozen ratio and reserve it against channel/Key budgets before
dispatch. Trusted-user wallet bypass still reserves cost from the validated
estimate. Increase a hold by the difference between cumulative cost targets,
never by the user delta. A no-work retry releases its previous cost hold, then
freezes the newly selected Key ratio and reserves that attempt's cost; it reuses
the existing user billing lifecycle.

Zero-cost attempts still validate identity, group, revision and activation, and
keep a durable zero-valued reservation when accounting is active. Their budget
admission must not be rejected solely by an exhausted positive-cost account:
update the coarse `ChannelBudgetAllows`/candidate prefilter as well as the locked
reservation check. r>0 attempts retain ordinary budget screening. Unknown future
zero user charge does not justify bypassing a positive-ratio budget prefilter.

All ratio parsing and conversion rejects invalid numbers before dispatch. Use
checked centralized quota conversion with the project's per-request ceiling and
checked ledger accumulation. A clamped oversized estimate is not a free/negative
cost and must fail admission even for an unlimited account. If accepted work
later produces an unrepresentable cost, retain the existing checked saturation
and durable reconciliation contract, attach an admin-only saturation marker and
never alter or refund the already-valid user charge to hide the ledger failure.
Normal accepted actual cost may exceed the estimate/limit and is recorded in
full; it blocks later positive-cost admission rather than rejecting settlement.

### Atomic task funding, durable target and idempotency

`InsertTaskWithBudgetSubmit`, `QueueTaskBudgetSettlement` and
`CommitTaskBudgetTerminalTransition` currently use one total for both funding
and ledger state. Split these concepts explicitly. Task.Quota, submit Total/Delta,
wallet/subscription/token mutations and usage transitions remain user amounts.
Inside the existing locked transaction derive/store desired user total and cost
total from the reservation snapshot, update the task's private cost snapshot,
then commit funding + task + durable cost intent together. Keep the existing lock
order, `tx` handle, terminal CAS and uncertain-commit recovery.

Idempotency comparisons must cover attempt identity, allocation revision,
snapshot version/ratio, user total, cost total, settlement revision, task ID,
final/refund flags. Same request/revision with different user totals is a conflict
even when r=0 makes both cost totals zero. Exact replay is a no-op; an older
revision cannot overwrite newer state. Desired-target replay applies only ledger
cost; it never repeats wallet/token/cache mutations. Submission recovery proves
both task and reservation identities/snapshots before claiming a committed result.

Full refund persists user total=0 and cost total=0; reverse the recorded cost
using original account epochs. Reset preserves active holds and affects only
period attribution, without refunding the user. Keep `ChannelBudgetOperation`
management-operation dedup and cached result semantics; its returned budget
values use the declared cost basis. Never repurpose reset/merge operations as
funding operations. Deleted/retired allocations retain late task accounting.

Add admin-only snapshot/cost fields to existing diagnostics where needed. Keep
public usage quantities, consume/refund log Quota and Channel.UsedQuota on their
existing user-charge basis under D1. Frontend budget labels must explicitly say
cost; existing user-charge views must not be relabeled as cost.

## 6. Metrics and frontend composition

Extend the bounded `GET /api/channel/concurrency` contract instead of per-row
polling. Preserve existing channel aggregate samples; add clearly named shared
pool and per-Key samples with stable decimal-string IDs, config revision, pool
kind, current, effective limit, scope and sample time. An inherited Key shows its
own current plus a shared-pool badge/current/limit; do not imply that it owns the
whole shared allowance. Channel total/limit and shared current/limit must not be
confused. Unavailable current is null, idle is 0, unlimited limit is null.

Enforce separate channel-ID and Key-ID bounds (proposed 200 each per request)
with explicit pagination or requested visible Key IDs. No 200-channel request
may expand into unlimited Key rows. Keep metrics credential-free, read-only,
batched and sensitive to unavailable/stale ownership evidence.

Reuse `use-channel-concurrency`, the provider/context and `ChannelConcurrencyCell`
with compatible props. Preserve shared 5-second refresh, hidden-tab pause and
last-good stale display. Extend channel columns, cards, details and Key management
rows; paginate/expand Key lists so every Key can be inspected without an
unbounded card. Clear identity-specific samples/drafts after ID/revision changes.

Use existing DataTable, dialogs, ConfirmDialog, group selection and
ModelMappingEditor before adding feature composition. Add separate Name, Groups,
concurrency and cost controls; retain Remark. Use `@/lib/format`, monetary
formatters and `toIntlLocale`. All new text goes through seven locales using the
existing hosted locale-artifact workflow. Label ratio as a channel/Key cost
multiplier and explicitly state that user charges use the existing pricing.

## 7. Migration, deployment and required verification

All execution is hosted. Root records exact source SHA, latest released tag/SHA
selected by CI, engine versions, command lines, run IDs and artifacts. The local
session does not run tests/build/lint/format/typecheck/installs/DB/probes/generators.

Extend the existing released-migration probe, not a root-level ad hoc program.
For real SQLite, MySQL and PostgreSQL: fresh startup twice; seed a representative
database using the actual latest released source, then upgraded startup twice.
Current CI provides MySQL 8.4/PostgreSQL 16 and records engine versions; retain
the exact observed SQLite/Redis versions. Cover minimum supported engines too
if any selected DDL/SQL depends on newer behavior. Preserve existing shared and
separate-log topologies; do not modify the log schema solely for these fields.

Seed duplicate credentials with different bindings, explicit empty model scopes,
legacy inherit/overlay mappings, long maps/remarks, retired allocations, live
holds, open tasks, pending desired settlements, resets, operation dedup records
and audits. Verify IDs/revisions/protocol/mapping/Remark/ownership/history/indexes
survive; new defaults are inherit/shared/ratio1. Save nondefault Name/Groups,
replacement-empty mapping, independent cap, ratio0 and fractional ratio after
first current startup, then prove second startup preserves them without repeated
DDL or rescaling. Existing-release probe code must still compile against that
release; use existing reflection/raw-column/interface compatibility patterns.

Drain old serving nodes and active upstream connections before switching to the
new capacity policy/Redis owner layout. Every serving/reconciling node must
understand version-1 costs before nondefault ratios are enabled. A mixed-version
node can bypass independent capacity or write a user amount into a cost ledger;
ordinary cache refresh cannot make such a rollout safe. Keep existing ledger
activation/batching/Realtime prerequisites under D3. Do not erase Redis records
or SQL history to make rollout pass.

Hosted regression gates:

- Real Redis, two clients/nodes: shared3+key3 permits six across both pools; the
  fourth request on the independent Key waits; channel0+key3 preserves both
  semantics. Channel3 plus explicit Key0 admits beyond three without spending
  shared slots; sibling inherited Keys still share3. Round-trip null/0/positive
  values and preserve legacy inheritance on upgrade. Same-channel alternate Keys, retry-budget0, FIFO overlap, grant
  cancellation, expiry/renewal/ownership loss and duplicate release conserve slots.
- Policy transitions/reorder/retirement, empty pools, stale revisions, failed
  publication and missing telemetry cannot allocate a fresh counter. Diagnostics,
  streams, WS reuse and task submission obey the same identity/lifetime rules.
- All three databases, cache on/off: per-group public models, bound compatibility
  under reviewed D2, exact mapping modes, copy/clear/reload, stale writes, single
  Key controls and full policy preservation in clone/remap/dedup.
- Costs: r=0/0.5/1/>1, invalid/overflow input, rounding at cumulative totals,
  exhausted-budget free-cost admission, trusted users, legacy/expression pricing,
  tools/violation fees, no-work retry to another ratio, accepted excess, refund,
  reset epoch, task restart, late deletion, uncertain commit, replay conflicts
  with equal zero costs but different user totals, and failed ledger persistence.
  Assert exact unchanged wallet/subscription/token/user-report values alongside
  independently correct channel and Key cost values.
- Existing backend suites and Linux race selectors; independent `GOWORK=off go
  build ./...` in relaykit/tokenkit if their files or public APIs change.
- Frontend affected interaction suites, seven-locale behavior, format/lint/type
  checks and production build on the delivered SHA; nonempty selectors/diff
  evidence are required. An empty changed-file selection is not verification.

After implementation, update existing backend database/error-handling specs and
relevant frontend guidance to the reviewed contracts. Do not add documentation
under `docs/` or plugin directories. Planning documents are not evidence that a
runtime or migration gate has passed.
