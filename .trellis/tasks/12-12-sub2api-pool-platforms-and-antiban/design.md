# Team 4 account routing and pool hardening design

## Authority and scope

The user-expanded scope is `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/plan-credentials-ui-and-sub2api-routing.md` §2 plus the appended account/Team 7 acceptance in `team4-lead-guidance.md`. It supersedes this file's earlier narrow slice. Implement account default weight and existing priority, per-channel bindings/overrides, explicit/group/platform/model selection, weighted priority tiers, healthy-account sticky selection, quota pause/resume, upstream cooldown/rate/concurrency protection, existing single-flight OAuth refresh, actual relay attribution, and the channel-side shared management dialog. Preserve Sub2API import/export and proxy identity. Team 7 exclusively owns account metadata (`pinned`, `hidden`, `group_name`, `tags`), CPA display isolation and `web/src/features/accounts/`.

## Field and write ownership

- Reuse `Account.Priority int` and `AccountInput.Priority *int`, default 50; explicit zero survives.
- Team 4 adds `Account.Weight uint`, `AccountInput.Weight *uint`, bound 0..1000000, default zero for old/new accounts. Effective same-tier weight is `weight + 10`, matching existing Ability neutral-weight semantics. Zero is not disabled; `enabled:false` disables a channel binding. Bindings use `*uint` with nil inheritance and explicit zero.
- Read Team 7's single `group_name`; never infer from tags. Pinned/hidden never affect scheduler eligibility.
- Quota policy is bounded configuration under `Extra.quota_protection`. The scheduler-owned `quota_paused` state must live in its own column, not editable/exported Extra. Policy revisions fence delayed responses even when settings go A -> B -> A. Manual status, schedulable, cooldown and credentials remain independent.
- All control-plane writes use the freshly locked account/channel and change owned fields only. Metadata-first, scheduling-first and concurrent different-field writes must survive. No configuration locks/writes in request admission.

## Quota sampling contract

Keep existing Claude/Codex legacy quota JSON compatible; adapt it once to the typed bucket scheduling projection. Generic native buckets retain explicit ID, unit, state and nullable quantities. Known zero is not missing; failed, partial, unit-mismatched or stale observations never imply zero. Strict remaining < pause threshold pauses; equality does not. Resume requires every configured bucket recovered at its optional hysteresis threshold, or a verified previously observed window reset. Clear only quota pause, never manual disable/error/unschedulable or other cooldowns.

Commit cached usage and its quota-state transition in the same guarded account transaction. Check exact credential/proxy/source/old cache and policy identity; latest sample wins including same-second results. A policy change invalidates old cached observations. Clearing protection immediately clears its own pause marker without enabling the account. Paused accounts remain refreshable by the background quota task.

## Channel configuration and selection

`ChannelSettings.account_pool` is optional: platform, legacy account_ids, authoritative optional bindings, optional group_names and bounded sticky_seconds. Present empty bindings means no explicit bindings; never resurrect legacy IDs. A group set is explicitly configured, not an implicit all-account fallback. Overrides do not mutate global Account or sibling channels. Model scopes are exact stored identities and intersect channel authorization. Root-only quick save updates only the pool JSON member atomically, keeping unrelated raw settings and audit.

Filter binding/platform/type/manual status/expiry/quota/cooldown/model/group before priority. Choose only within the lowest eligible priority tier using effective weights. Exhaust local-ineligible candidates before moving to a lower tier. Stickiness is scoped to channel + authenticated user + optional bounded hashed session and has finite TTL. Reuse only a still-bound eligible account; never let stale sticky state override unbind/disable/quota/cooldown.

## Real relay and safety gate

Baseline 8c72298c has no production AccountPoolCandidates caller, no account-pool channel, and no atomic global-account capacity API. The preserved pX relay delivery/contract identifies type64 and the shared global-account lease dependency. Do not silently implement an account-backed attempt using ordinary channel-only/local counters, stack leases, or bypass active billing allocations. Runtime must use the existing request-wide billing/retry lifecycle, real stable allocation, one TTL-backed channel+account lease, final header identity fence, refresh outside generation capacity, and no replay after delivered output/known work. Empty pools dispatch zero upstream requests and ordinary channels do not read accounts.

Actual-attempt account ID/name is captured at dispatch, never inferred from binding order. Persist it only in admin log metadata; ordinary self/token/export/filter responses must not leak account information. Error Monitor dimensions must own the captured attempt fact independently of retention-managed logs.

## UI reuse

Channel row actions and create/edit drawer compose one shared wide AccountPoolManageDialog, shared Dialog/StaticDataTable/LoadingState/ErrorState and existing quota presentation. Drawer apply is local draft only; cancellation writes nothing. Menu save uses the dedicated pool endpoint. Identity-scoped abortable queries and generation fences discard late actor/channel/closed results. Seven locale keys, Vitest and real setup/login/API Playwright source accompany UI changes. Account-page UI remains Team 7-owned.

## Validation boundary

Latest user fast-path forbids local tests/builds/verification loops. Author focused regression sources and use only git status and git diff --check (plus gofmt on touched Go files). No local build, vet, Go tests, Vitest or Playwright pass is claimed. Root's integrated PR must execute fresh/released upgrade/idempotent SQLite/MySQL/PostgreSQL, real Redis, Linux race, independent relaykit build, frontend and real embedded-browser checks. Record authored/source-reviewed versus actually executed evidence separately. No commits/pushes/main-checkout edits from this agent.
