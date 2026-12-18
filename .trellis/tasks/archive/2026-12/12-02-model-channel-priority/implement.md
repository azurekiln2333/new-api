# Implementation and ownership plan: model + Key route priorities

Status: planning. The user confirmed this task's product scope in the 2026-12-04 brief, sections 2.1 and 4. The PRD and design now define allocation-level routing. This file authorizes **no production source edit** by itself. Root `w5D:pV` owns repository/index/commit/push and releases each exact source slice only after the affected-file owner confirms it is safe. Current concurrent work remains authoritative; no worker restores or replaces a whole file to match an older branch.

## 1. Hard boundaries

- While this document is being completed, only `.trellis/tasks/12-02-model-channel-priority/{prd.md,design.md,implement.md}` are in scope. No production code, test, locale, generator, workflow, task JSON/log, research report, or other task document is authorized.
- Future implementation is root-scheduled against the live checkout. Before a source slice starts, root checks the current working tree and asks its current owner for handoff. A peer's staged, unstaged or untracked work is preserved. A file shared with another active task is not edited until that owner releases an exact slice; absent release, report a blocker and keep the change in an interface proposal.
- No `git checkout`/restore/reset, whole-file replacement, index write, branch switch, commit, push, production DB probe, local build/test/lint/format/typecheck/install/generator or cleanup. Root performs repository operations and all validation in hosted GitHub Actions.
- Every source owner reads root `AGENTS.md`, these three task docs and the relevant existing code before work. Any frontend owner also reads `web/AGENTS.md`, shadcn-ui, i18n-translate, and inspects reusable components/call sites. Any owner touching billing paths, quota preconsume/settlement/refund, budget accounting fields or billable request multipliers reads `.agents/rules/billing.md` in full before planning/review. Do not change billing/cost semantics in this feature.
- Keep channel-priority and Key-policy compatibility. No unrelated UI/copy/default/entry-point changes, feature removal, or catalog filtering beyond the confirmed runtime/model/group eligibility contract.

## 2. Ownership model: one file, one active owner

Root maintains the live owner table and exact handoff record. Names are responsibilities, not the old A/B/C/D/E/F/G/H letter assignments; the earlier letter table is superseded. No two owners edit a common file concurrently. A request to change a peer's file is a small proposal; the file's current owner applies it or root grants a sequential transfer.

### Slice 0 — root baseline and source interfaces

**Owner:** root `w5D:pV` (read-only inventory and coordination; source write ownership only when explicitly released).

- Record the live branch/SHA and `git status` attribution without touching the index or cleaning any file.
- Resolve in writing the current owner/handoff for any shared file affected by upstream-response controls or other active tasks. In particular, do not assume the current tree matches the obsolete task branch.
- Ask the capacity owner for a bounded allocation target/lease/grant contract and the existing endpoint owner for a bounded stable-ID concurrency sample contract. Ask the route-metric owner to settle the mergeable TTFT distribution/retention contract. Freeze these signatures before consumers depend on them.
- Freeze API wire contracts: int64 allocation IDs as canonical decimal strings; exact model/group scope; candidate revision; explicit mode; route/tier/disable states; sample unknown/unlimited/stale semantics; error/conflict responses.
- Root reviews compatibility and assigns the following non-overlapping slices. If current concurrent changes occupy a listed file, phase moves behind a recorded handoff; no parallel edits.

### Slice 1 — route-policy persistence and CAS

**Owner:** one backend route-policy owner; exclusively owns the new route-policy implementation files and its selected migration registration file after release.

- New files for route policy: stable channel+allocation plan DTOs, explicit inherit/custom scope state, ordered candidate persistence, per-model channel/Key disable state, inherited within-channel Key order, revisions, transaction/CAS/undo/reset and exact scope digests.
- Existing `model/main.go`: root grants a narrow, sequential migration-registration hunk after inspecting current peer edits; the owner must not rewrite or reformat unrelated migration entries. If that hunk cannot be isolated safely, root's designated model-file owner applies the patch.
- Existing `model/model_channel_priority.go`: current channel-only model-priority API/storage remains intact. Do not replace or rename its contract. Add a separate Key-aware layer and a compatibility adapter only where an exact accepted API requires it; root resolves whether extension is a separate file or a small sequential change after the existing owner releases the file.
- Lock candidate rows deterministically where supported; update all affected policy rows atomically. CAS revision includes exact candidate identity/revision and relevant scope/order/disable state. Stale writes do not write. Undo uses nullable/presence state, reset touches one scope.
- Deliver saved transaction/API signatures and migration model to runtime, controller and test owners. No locale or router edits in this slice.

### Slice 2 — route catalog and eligibility resolution

**Owner:** one routing/model owner; receives only the individual files root releases. Do not overlap slice 1's new persistence files.

- Define one server-side candidate resolver for `(exact routed model, concrete group)` returning stable allocation IDs and the existing channel/Key data needed for eligibility, priority, weight and status. Reuse existing group/model/mapping and bound-user checks; do not duplicate weaker frontend-only rules.
- Existing likely integration files include `model/channel_cache.go`, `model/channel_constraint.go`, `model/ability.go`, `model/channel.go`, `model/channel_key_entry.go`, `service/channel_select.go`, and `middleware/distributor.go`. These files are currently shared/high-collision surfaces. Root assigns each file to one owner only after a file-level handoff. No broad rewrites or ownership-by-hunk concurrency.
- Keep exact-name-first/model-alias fallback, auto-group order, pins, affinity, model scope, mapping, per-Key groups, channel/Key status, budget eligibility, and user-bound allocation. Do not use priority to expand authorization.
- In inherit mode, use live channel priority/weight plus optional independent within-channel Key order. In custom mode, use the saved allocation candidate plan. Append missing current candidates in stable ID order as New draft entries, not implicit writes.
- Return disabled/ineligible historical entries for display/order preservation where safe, while ensuring the runtime dispatch set excludes them. Never return credentials in catalog/order DTOs.

### Slice 3 — allocation admission and request lifetimes

**Owner:** current capacity-coordinator owner, then one relay integration owner after coordinator signatures freeze. This is a sequential handoff, not concurrent shared-file work.

**Coordinator owner** owns the capacity implementation file(s) root releases (likely `service/channel_capacity.go`, `service/channel_wait.go`, `service/channel_capacity_metrics.go` and the concurrency controller DTO file only if released). The owner must retain existing lease guarantees and coordinate with `12-03-key-capacity-accounting`:

- Null Key cap -> channel shared pool; N=0 unlimited. K>0 -> stable allocation's independent pool; explicit K=0 -> unlimited and bypass shared cap. Aggregate finite limit is `N + ΣK`; any eligible unlimited pool yields unlimited aggregate.
- Redis pool scope is all nodes; absent Redis scope is the process/instance. Never silently treat finite coordinator failure as an available slot.
- Admission and queue grant identify `(channel ID, stable allocation ID, pool kind, policy generation)`. Immediate acquire and queued grant share one atomic admission rule. A grant already owns capacity and MUST NOT be acquired a second time.
- Recheck allocation ID/revision, model/group access, disable state and policy generation after wait. Release raced invalid grants exactly once. Safe transitions/recovery cannot reset live owner counts or admit uncounted work.
- Return bounded allocation-level samples with decimal-string IDs and explicit current unknown/limit unlimited/stale/scope semantics. No credentials; no unbounded fan-out from channel batch size.

**Relay integration owner** then owns each specific caller file only after its current file owner releases it. Candidate files include `controller/relay.go`, `middleware/distributor.go`, `relay/responses_websocket.go`, `service/midjourney.go`, diagnostic/channel-test, balance/model-discovery and other management request callers. Active upstream-response-controls work has overlapping controller/relay files: do not modify them concurrently or erase its work. Root orders the handoffs by exact file and freezes each change before the next owner.

- Select an allocation before admission. Independent Key saturation tries another eligible Key, including same-channel siblings, without spending upstream retry budget; shared saturation leaves independent pools available. Respect pin/affinity/bound-user constraints.
- After a grant, attach the exact selected allocation to request context; dispatch using that allocation. When trying another candidate, release the prior attempt's lease before acquiring the next. No outer shared-channel lease plus inner Key lease for one attempt.
- Keep HTTP/SSE leases through body/plugin cleanup and release on success/failure/cancel/disconnect. Handle each Responses WS response turn according to the actual upstream connection and request boundary so idle downstream sessions are not miscounted as upstream work; coordinate with its active task owner. Task submit exchange ends its lease when submission completes, not during remote polling. Diagnostics hold only for the diagnostic upstream exchange. Test all setup/revalidation failure paths and exact-once release.
- Existing capability pinning, channel capacity queue deadline, upstream retries, response status and health behavior are preserved. Local capacity refusal is not an upstream health failure.

### Slice 4 — durable route performance

**Owner:** one performance-metric owner on new per-route model/metric files; request-boundary instrumentation files are sequentially released by their current owners.

- Existing `pkg/perf_metrics` and `model/perf_metric.go` store model/group aggregates, with existing activation/flush behavior. Do not claim these are per-channel/Key metrics. Add bounded hourly route observations keyed by exact model/group/channel/stable allocation ID and use actual selected allocation identity.
- Capture per-upstream-attempt TTFT where observable, elapsed duration, and outcome. Preserve attempt vs outer request semantics; define handling of retries so each actual selected allocation has the intended observation and avoid duplicate request-level records. No first response means no TTFT sample, not zero latency.
- Store a bounded mergeable distribution sufficient for p50/p95 (document histogram boundaries and deterministic percentile estimate); sum/count alone cannot implement percentiles. Respect existing metric activation/retention. Persistence failure/missing table cannot block routing; do not use request logs as the source.
- Add bounded range query for 1h/24h/7d and visible sample count. UI sorting from TTFT is a local draft; persist only on explicit plan save under current CAS revision. No sampled candidate is dropped; unmeasured entries remain ordered at the end.
- Instrumentation changes to `relay/common/relay_info.go`, request finalization, `controller/relay.go`, task completion or stream paths require separate sequential ownership of each file; do not combine them under the new-store owner by implication.

### Slice 5 — controller/API

**Owner:** one route controller/router owner with exclusive ownership of released files.

- Add/read route catalog and order endpoints, explicit inherit/custom/save/preview, disable/un-disable, inherited Key-order changes, undo/reset, and bounded route stats. Preserve current channel-priority endpoints. Return no secrets.
- Admin channel-read gates reads; channel-write gates mutations. Validate exact scope, decimal-string ID, duplicates, candidate membership and full current revision server-side. Preview is non-mutating. Stale revision has a stable translatable conflict response; no partial write.
- Existing `router/channel-router.go` is a shared registration file. Root releases one sequential route hunk; no broad router rewrite. Do not change route registration from another owner concurrently.
- Existing JSON paths use `common` wrappers in root module business logic. Use project console response/error conventions and keep permission tests in an already suitable controller/router test file, with no scattered test file creation.

### Slice 6 — frontend route view and localization

**Owner:** one frontend owner for route view/API/types; a separate locale owner only after UI keys freeze. Work is on released paths only.

- Existing model priority UI/API/order-hook paths are the natural composition point: `web/src/features/models/model-priority-api.ts`, `types.ts`, `hooks/use-model-priority-order.ts`, `components/model-priority-section.tsx`, `model-priority-list.tsx` and existing `__tests__/model-priority.test.tsx`. The implementation files are not all present in every earlier branch; inspect live tree. Keep one owner for the overlapping existing model priority files; do not split adjacent hunks among workers.
- Extend the current full-width expandable model-card layout to show one route row per channel+Key, stable decimal-string IDs, New/disabled/ineligible states, inherited/custom mode, group constraints, explicit save, undo/reset and stale conflicts. The top search and group selector stay. Preserve the existing channel-priority page/API and current model catalog behaviors.
- Reuse current drag/keyboard/drop helper, ConfirmDialog, status/channel components, `useChannelConcurrency`, concurrency context and existing shared UI primitives after inspecting behavior and call sites. Add a compatible opt-in tie/ID behavior only if necessary; default channel page behavior cannot change. Do not start per-row polling. Only expanded visible candidates request bounded allocation samples; unknown, unlimited, stale and scope remain distinct.
- Stats windows display 1h/24h/7d. TTFT sort changes an unsaved draft and labels its source window; explicit save is required. Cancel/switch group/model/user/session clears draft and old expansion, cancels reads and prevents stale response publication.
- Before changing UI read `web/AGENTS.md` and the shadcn-ui skill, inspect relevant components, plus the i18n-translate skill before any UI text or locale work. Put strings through approved seven-locale workflow; do not write locale JSON manually or locally run its generator.
- Keep tests in existing `web/src/features/models/__tests__/model-priority.test.tsx` where fit. A proposed additional test file requires root approval and must cover a distinct contract rather than split this feature across files.

### Slice 7 — hosted regression and compatibility

**Owner:** one backend test/migration owner on existing test files and released migration CI files; one frontend test owner on the existing model-priority suite. Test owners do not edit production files owned by another slice.

- Prefer extending `model/channel_priority_test.go`, existing allocation/capacity/channel wait/relay suites, and the current model-priority frontend suite. Reuse explicit deterministic fixtures. Do not scatter the same feature test into model, service, controller and middleware layers solely because the call chain crosses them.
- Cover cache and DB selection, exact/alias model, group/custom/inherit resolution, tier weights, stable decimal IDs, candidate append, disable and fallback, CAS/undo/reset, Key group access, capacity pools, queue grant revalidation/no double acquire, release ordering/lifecycle, TTFT samples/percentiles, permissions and cancellation/stale view behavior.
- If any schema or database behavior changes, run fresh and latest-release migration upgrades twice on real SQLite, MySQL and PostgreSQL in hosted CI; report actual engine versions/commands/results. Missing-table startup and cache reload fallback must be exercised. Keep compatibility probe code able to compile against the released source.
- Run full relevant CI selectors on the delivered SHA, including frontend checks and route tests; report exact Actions run links. No local validation.

## 3. Dependency gates and handoffs

1. Root freezes the three documents and captures the live source baseline/peer ownership. No runtime worker starts by reading obsolete owner letters as permission.
2. Root gets a written, bounded capacity-target/grant contract from the owner of `12-03-key-capacity-accounting` and checks that the two specs agree on null/zero/positive semantics. Any conflict returns to root; no second allocator is invented.
3. Route-policy owner posts API/ID/revision/schema contract. Route-catalog owner reviews eligibility and returns one canonical stable candidate shape. Root freezes compatibility/API signatures.
4. Capacity coordinator posts stable allocation pool identity, policy generation, grant ownership, revalidation/release and telemetry DTOs. Relay integration cannot begin before this handoff.
5. Metric owner posts attempt identity, histogram, retention and failure behavior. Relay boundary owners confirm each path's actual selected allocation and once-only outcome capture.
6. Controller freezes request/response/error wire types. Frontend starts only against that contract. Locale owner receives final string keys after UI freeze.
7. Test owner adds regressions in the agreed existing suites; independent review traces every path and reports exact file/function/contract defects to its current owner.
8. Root freezes each non-overlapping source slice, runs hosted CI/DB matrix on the exact final SHA, records results and only then marks implementation complete. Any unowned/shared path or failed hosted gate remains an explicit blocker.

## 4. Required end-to-end trace/review

Reviewer follows a normal request from ingress through exact/alias model selection, group/auto expansion, catalog eligibility, priority tier/channel weight, allocation selection, capacity acquire/queue, post-grant revalidation, request context, upstream dispatch, TTFT/outcome recording, retries, and lease release. Repeat for SSE, Responses WS, task submission/polling distinction, channel test/diagnostic, model discovery and bound-user/pinned/affinity paths. At each step record file/function and answer:

- Is the route candidate `(channel, stable Key ID)` or has it collapsed to channel/position?
- Which exact group and model name authorize it?
- Does local Key/shared-pool rejection continue the right candidate without consuming upstream retry budget?
- Is the lease already counted (queued grant), and who releases exactly that lease if revalidation fails?
- Does retry release before selecting/readmitting a new allocation?
- Does metrics record the actually selected Key once, without depending on logs?
- Are custom plan changes protected by full scope/candidate CAS and undo/reset isolation?
- Are p50/p95 backed by a distribution, and does unknown remain different from 0?

A path that cannot be verified is not silently treated as inherited behavior; name it as a blocker for its current file owner.

## 5. Completion checklist

- [ ] Root records live branch/SHA and source ownership handoffs; no peer work restored or overwritten.
- [ ] Allocation-level DTO/policy/selection/admission contracts are frozen across this task and Key capacity task.
- [ ] Search + group + full-width model cards render eligible channel+Key entries with decimal-string IDs.
- [ ] Inherit/custom, within-channel inherited Key order, explicit custom cross-channel/same-channel order, New append, disable, reset and undo obey PRD scope.
- [ ] Stable group/model authorization and all preexisting candidate constraints are checked at both selection and post-queue revalidation.
- [ ] N+sumK pools, explicit zero/unset semantics, allocation-level queue grants and exact-once release pass hosted multi-node tests.
- [ ] Durable per-route metrics expose TTFT p50/p95, success and count for 1h/24h/7d independently of logs; sorted order is draft-only until explicit CAS save.
- [ ] All added UI/API strings have seven locales; existing channel-priority functionality remains unchanged.
- [ ] Hosted real SQLite/MySQL/PostgreSQL fresh/upgrade/idempotency gates and relevant backend/frontend checks pass on final SHA. Exact versions and Actions run IDs are recorded.
- [ ] Any unverified/currently shared file, unavailable runtime path or failed CI job is named as a remaining blocker. Do not claim completion before all applicable gates pass.

## 6. Remaining blockers (technical, not product approval)

1. **Capacity API and transitions:** the exact allocation lease/grant API must be reconciled with `12-03-key-capacity-accounting`, including safe live owner accounting across pool-policy transitions. A design that merely changes the channel counter key or increments twice is not acceptable.
2. **Per-path handoff:** active upstream-response-controls work shares several relay/controller paths. The current owner must release each exact file before any integration; queued grants, WS turns and management/diagnostic requests each need a named lifetime owner.
3. **Weight semantics:** finalize a deterministic rule for cross-channel custom Key order that preserves channel-level weighted peer behavior and does not multiply a channel's weight by its Key count. The PRD invariant stands; the owner must provide a fixture proving it.
4. **Bounded Key samples:** existing channel concurrency hooks/endpoints describe channel-level samples. Freeze a bounded allocation-ID batch contract, explicit unknown/unlimited/stale semantics and polling reuse before building the UI; no one-Key-per-row request fan-out.
5. **TTFT distribution:** the current performance store supplies model/group aggregate timing, not route-keyed per-allocation percentiles. Freeze histogram boundaries, merge semantics, metric activation/retention and exact-once attempt capture before schema/instrumentation edits.
6. **Source authorization:** this task currently authorizes document edits only. Root must release specific source files after the three docs are reviewed. Until then no runtime/locale/test implementation should be inferred from this plan.

These blockers require owner-to-owner interface review and hosted evidence, not another user decision. The three planning documents are the complete deliverable for this assignment; they do not assert that runtime behavior or CI gates are already implemented.
