# Eight-Pi implementation and verification handoff

Status: planning, 2026-12-03. The user authorized the feature; this document is a
concrete ownership draft for root's design review, not a new user-approval gate.
Root releases implementation after reviewing `design.md`. No Pi starts production
edits from this draft alone. D1-D4 are adopted compatibility decisions; do not
re-ask them.

## Workspace and collaboration contract

- Use only `E:/MyNewProjects/My2KProjects/new-api`. Preserve every peer edit and
  the active upstream-response-controls work. No source/Git writes outside the
  root-released file ownership. No branch changes, commits, pushes or PRs by Pi.
- No local build/test/lint/typecheck/format/install/database/probe/generator.
  Root owns Git, hosted checks, formatter/locale artifacts and final integration.
  Do not create worktrees, copies, backups or delete files. Approved temporary
  artifacts belong under `E:/MyNewProjects/Temp/` only.
- Every dispatch must state: you are not alone in this checkout; do not revert
  peers, and adapt to current source. Read the named manifests and task artifacts.
  All billing owners/reviewers read `.agents/rules/billing.md` in full; read
  `pkg/billingexpr/expr.md` when tracing expression estimates/settlement. UI owners
  read `web/AGENTS.md`, shadcn-ui and i18n-translate skills and candidate components.
- New Pi sessions use `newapi/gpt-6.1-sol`, thinking `max`. Restart broken/100-turn
  sessions; after three repeated concurrency-limit failures use
  `newapi/deepseek-v4.1-flash` for that assignment. Root manages those sessions.
- Ownership means the whole named file unless a sequential handoff is explicitly
  recorded below. Send needed edits in another owner's file as a patch proposal;
  the owner applies them. No concurrent hunk ownership in the same file.

## A-H ownership draft

### A — authoritative Key schema, management and mapping

Own production files:

- `model/channel_key_entry.go`
- `model/channel.go`
- `model/main.go`
- `controller/channel_key_allocations.go`
- `controller/channel.go` during phase A only

Deliver the unified policy fields, null/zero defaults, mapping modes, stable-ID
projection, persistence selected columns, migration integration, policy generation,
revision-checked management action/DTO, single-key support, audit and dedup policy.
Implement the shared group/mapping helpers in model/channel.go from B's agreed
contracts. Preserve all clone/remap/legacy update paths in these owned files.
E requests budget schema startup changes through A. C requests capacity-policy
generation/mutation fencing through A. Do not let feature defaults rewrite
existing allocation IDs/revisions or empty allowlist semantics.

Publish before consumers edit: exact field/storage definitions, Key management
request/response examples, mapping-mode compatibility, group helper signatures,
capacity-policy revision accessor and safe snapshot/copy behavior.

After schema/API review and saved-file handoff, release `controller/channel.go`
to D for management-admission integrations. A then submits any remaining edit
for that file to D; it does not reopen concurrent ownership.

### B — group eligibility and routing projections

Own production files:

- `model/ability.go`
- `model/channel_cache.go`
- `model/channel_constraint.go`
- `model/channel_publication.go`
- `service/channel_select.go`
- `middleware/distributor.go`
- `controller/model.go`
- `controller/user.go`

Use A's one eligibility predicate and mapping resolver. Make per-group public
model derivation agree across abilities, cache initialization, incremental
publication, filters and both model-list APIs. Preserve bound-user empty-group
compatibility; explicit Key groups restrict bound/public routes, never pricing.
Publish the selected stable allocation plus effective routing group to C/D/F.
Update same-channel selection and excluded-entry plumbing with C/D; no silent
fallback to an unauthorized Key. Ask A to change helpers in model/channel.go and
E to change locked ledger validation; do not duplicate these rules.

### C — capacity coordinator, queue and samples

Own production files:

- `service/channel_capacity.go`
- `service/channel_wait.go`
- `service/channel_capacity_metrics.go`
- `service/channel_diagnostic_capacity.go`
- `service/channel_management_request.go`
- `controller/channel_concurrency.go`

Before editing, post the bounded owner-index/policy-generation algorithm for
shared/independent transitions, lost-state recovery, zero-limit telemetry and
Redis atomic key layout to A/D/H/root. This is a technical contract review within
the feature, not user reauthorization. No admission implementation may rely on
revision-partitioned counters or an unbounded Lua scan.

Implement strict stable-Key pools, explicit Key0 unlimited, null-only shared-pool inheritance, same primitive for
immediate/queued grants, bounded pool-aware candidates, ownership renewal/loss,
idempotent release and read-only bounded samples. Preserve instance versus cluster
truth and unlimited telemetry behavior. Publish exact target/lease/grant and
management-call signatures before D updates callers. New common response error
codes or router changes require root-assigned additional files; reuse existing
local capacity errors when their semantics cover the case.

### D — relay and management capacity integration

Own production files:

- `controller/relay.go`
- `controller/channel_budget_admission.go`
- `relay/responses_websocket.go`
- `service/midjourney.go`
- `controller/channel-test.go`
- `controller/channel-billing.go`
- `controller/channel_balance.go`
- `controller/channel_inference.go`
- `controller/channel_upstream_update.go`
- `controller/codex_usage.go`
- `controller/ratio_sync.go`
- `service/codex_channel_models.go`
- `relay/channel/gemini/relay-gemini.go`
- `relay/channel/ollama/relay-ollama.go`
- `controller/channel.go` only after A explicitly releases it

Trace every existing capacity/management call site. Select the actual Key before
admission, use C's already-counted grants, revalidate current group/mapping/revision
and release at the real body/connection boundary. Try independent eligible Keys
after shared saturation and sibling Keys after independent saturation, without
using upstream retry budget. Keep pins, strict binding, WS locked identity and
single request wait deadline. Preserve task submit-only lifetime and management
preview/saved identity. Do not alter the active task's upstream-status, response
capture or safe-message changes in these files; root resolves overlap before
releasing ownership. Relay task integration in `relay/relay_task.go` is F-owned.

### E — durable independent cost ledger and task storage

Own production files:

- `model/channel_budget.go`
- `model/channel_budget_store.go`
- `model/channel_budget_adjust.go`
- `model/channel_budget_activation.go`
- `model/task.go`

Add separate user-base/cost totals, versioned frozen ratio identity, zero-ratio
admission, compatible legacy rows and exact replay/conflict checks. Existing
account/item quota fields represent cost; task quota and funding remain user
amounts. Keep task insert/terminal transition funding + task + cost-intent atomic,
uncertain-commit proof, reset epochs, retained late settlement and replay that
never repeats funding/cache effects. Extend the narrow allocation projection and
locked group validation using A/B's approved helper; do not leave a budget-only
access bypass. Preserve activation prerequisites. Publish reserve/settle/task API
contracts and compatibility migration semantics before F/H consume them.

Use existing centralized checked arithmetic. If a reusable root-only cost
snapshot type is required to avoid an import cycle, propose the exact path to
root before adding it; keep the model/relay boundary free of a reverse import.
No `PriceData` or expression-engine pricing change belongs in this owner scope.

### F — attempt and async cost lifecycle integration

Own production files:

- `service/budget_attempt.go`
- `service/budget_attempt_dispatch.go`
- `service/billing.go`
- `service/task_billing.go`
- `relay/common/relay_budget.go`
- `relay/common/relay_info.go`
- `relay/relay_task.go`

Freeze the selected ratio in E's reserve result, keep user estimates intact,
derive independent cost targets and preserve user amounts through final fees,
retry release, tasks, completion adjustments/refunds and durable reconciliation.
Retain exact user wallet/token/subscription, task quota, Channel.UsedQuota and
usage-report semantics. Zero cost is still an attributable operation; uncertain
ledger outcome is never a reason to refund a committed user charge.

Coordinate D's caller changes and B's selected allocation. Ensure legacy task
origin/locked selection in relay_task.go receives group/mapping/capacity identity.
Extend existing admin-only cost/saturation diagnostics inside owned files; ask
root for specific log helper or task submission store files only after tracing a
required call. Do not make blanket changes to user pricing, provider usage or
task-plugin APIs. Any actual task-plugin/host contract edit needs the plugin API
read gate and separately released ownership.

### G — frontend contract, controls, samples and locales

Own production files:

- `web/src/features/channels/types.ts`
- `web/src/features/channels/api.ts`
- `web/src/features/channels/hooks/use-channel-concurrency.ts`
- `web/src/features/channels/components/channels-provider.tsx`
- `web/src/features/channels/components/channel-concurrency-context.tsx`
- `web/src/features/channels/components/channels-columns.tsx`
- `web/src/features/channels/components/channel-card.tsx`
- `web/src/features/channels/components/drawers/channel-details-drawer.tsx`
- `web/src/features/channels/components/drawers/channel-concurrency-summary.tsx`
- `web/src/features/channels/components/dialogs/multi-key-manage-dialog.tsx`
- `web/src/features/channels/components/dialogs/multi-key-table-row-actions.tsx`
- `web/src/features/channels/components/dialogs/multi-key-model-mapping-editor.tsx`
- `web/src/features/channels/components/dialogs/multi-key-quota-editor.tsx`
- `web/src/features/channels/lib/multi-key-utils.ts`
- `web/scripts/add-missing-keys.mjs`

Extend shared components; use exact A/C API contracts. Separate Name/Remark,
inherit/subset groups, full-map replacement/clear/copy, shared versus independent
capacity and cost-only multiplier. Distinguish channel aggregate, shared pool,
Key own current, unavailable, stale and inactive cost accounting. Every Key is
inspectable via bounded expansion/pagination. Preserve shared refresh and no
per-row polling. Search group selector/dialog/table candidates before composing
new UI. Propose any genuinely required new component path before creating it.

G also owns existing affected UI tests:

- `web/src/features/channels/components/__tests__/multi-key-manage-dialog.test.tsx`
- `web/src/features/channels/components/__tests__/multi-key-key-scope.test.tsx`
- `web/src/features/channels/components/__tests__/multi-key-layout.test.tsx`
- `web/src/features/channels/components/__tests__/model-mapping-editor.test.tsx`
- `web/src/features/channels/components/__tests__/channel-details-entry.test.tsx`
- `web/src/features/channels/components/drawers/__tests__/channel-details-drawer.test.tsx`
- `web/src/features/channels/hooks/__tests__/use-channel-concurrency.test.tsx`

Prefer extending these suites; root releases any additional existing test file.
Add translation generator entries for all seven languages; root runs/applies the
hosted locale artifact, and G does not generate locale JSON locally.

### H — independent backend regression, migration proof and spec review

Own existing verification files:

- `model/channel_budget_test.go`
- `model/channel_settings_test.go`
- `model/channel_plugin_credential_test.go`
- `controller/channel_multi_key_test.go`
- `controller/channel_budget_runtime_test.go`
- `controller/channel_budget_routing_test.go`
- `controller/channel_concurrency_test.go`
- `controller/channel_pin_retry_test.go`
- `controller/channel_test_request_test.go`
- `controller/channel_upstream_update_test.go`
- `service/channel_capacity_test.go`
- `service/channel_wait_test.go`
- `service/task_billing_test.go`
- `.github/scripts/released_migration_probe.go`
- `.github/workflows/ci.yml`

Ownership is permission to extend an appropriate existing suite, not a requirement
to touch every listed file. Concentrate cases by observable contract; avoid
duplicated fixtures/assertions across layers and new scattered test files.
Preserve frozen upstream-response/priority fixture fixes. H may review all saved
production sources but sends fixes to their owners until root changes ownership.

After implementation is saved and reviewed, H owns sync of the existing
`.trellis/spec/backend/database-guidelines.md` and
`.trellis/spec/backend/error-handling.md`; do not claim planned behavior is already
implemented. Root can release the exact model-identity/node-coordination spec if
the final implementation establishes an additional durable contract.

## Integration order and review checkpoints

1. Root reviews design and releases this task's source ownership after avoiding
   overlap with the active upstream-response-controls task. Capture current
   source SHA and pre-existing work; no Pi reverts it.
2. A publishes schema/API/group/mapping contracts; C publishes bounded capacity
   and policy-change contracts; E publishes dual-amount snapshot/idempotency
   contracts. B/D/F/G/H review those interfaces before edits depend on them.
3. A/E implement their compatible schemas; B integrates access; C integrates
   coordinator; D/F integrate released runtime interfaces; G consumes frozen DTOs.
   D's controller/channel.go work waits for A's explicit handoff.
4. H writes focused regressions against agreed observable contracts in existing
   suites, then reads every actual call path for skipped queue, management,
   single-key, task and cost-replay cases. Owners self-fix concrete findings.
5. Root freezes and commits each complete slice, creates the branch/PR, runs
   hosted validation, applies authoritative formatter/locale artifacts and follows
   all required jobs through success. H checks nonempty selectors and branch
   evidence against the exact delivered SHA.
6. H updates specs after behavior is proven; root closes task records only after
   accepted design, code and all mandatory gates are complete.

## Hosted acceptance matrix

| Gate | Required evidence |
| --- | --- |
| Schema | Real SQLite/MySQL/PostgreSQL fresh startup twice plus latest released-source upgrade startup twice; saved tag/SHA, DB versions, schema/index/data manifests and second-run stability. Extend `.github/scripts/released_migration_probe.go`; preserve its ability to compile against the release source. |
| Costs | Existing `TestChannelBudgetDatabaseMatrix` plus appropriate attempt/task suites: unchanged user debit, independent cost, ratio0, fractional cumulative rounding, full refund/reset epoch, legacy snapshots, task restart/deletion, failed commit/reconcile and exact replay/conflict. |
| Capacity | Existing ChannelCapacity/ChannelWait/ChannelBudget routing suites with real Redis and two clients; pools 3+3, 0+3, sibling fallback, stale grants, policy transitions, renewal/loss, FIFO/cancel, management/SSE/WS/tasks and no leaked slots. |
| Access/mapping | Existing multi-Key/model visibility and mapping suites on all three DBs with cache on/off, bound empty-group compatibility, explicit subset restriction, replace-empty semantics, clone/remap/reorder/dedup/single-key round trips. |
| Races/full Go | Existing hosted `-race` selectors and full affected package jobs; extend selectors if new case names would be skipped. Required fixtures fail instead of skipping on unavailable configured engines. Independent modules build with GOWORK=off if affected. |
| Frontend | Affected interaction tests, seven locales, hosted formatter, full lint/typecheck and build. Assert edit/cancel/save/error, ID change, single/multi-Key, bounded lists, polling visibility, unavailable/stale samples and distinct cost labels. |
| Delivery | Exact source SHA + Actions run IDs; no omitted branch/matrix evidence or empty diff selector presented as a pass. Root owns branch/PR/merge and repository cleanup. |

The existing CI records MySQL 8.4/PostgreSQL 16 and actual SQLite/Redis versions;
record observed values rather than copying assumed versions into a result.
Version-dependent SQL also requires minimum-supported-engine coverage. Keep
shared/separate log topologies wherever the existing migration code touches both.

## Remaining decisions

No further product approval is requested. Remaining work is technical design
review of C's bounded live-policy transitions/recovery and A/E's exact schema/API
compatibility. If implementation proves a confirmed rule cannot be met without
changing user-visible semantics, report the specific evidence to root before
choosing that change. Until root releases ownership, this task stays planning.
