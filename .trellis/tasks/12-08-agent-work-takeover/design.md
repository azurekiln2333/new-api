# Takeover coordination design

## Authority and boundaries

This is the parent coordination task for inherited deliverables. Its direct work is handoff recovery, ownership reconciliation, Git/CI integration and durable delivery evidence. It introduces no application API or schema. Existing feature worktrees remain the implementation boundary; independently delivered new slices can receive child tasks when scheduled, with explicit prerequisites and feature-specific planning artifacts.

Current user instructions and the active Trellis workflow take precedence over historical session notes. In particular, the old session's refusal to create Trellis tasks was superseded by the user's explicit 2026-12-08 approval. Closed supervisors receive no continuation messages. Existing Pi assignments are preserved; this task does not reset their sessions or change their models merely to acknowledge the handoff.

The user's 2026-12-09 follow-up explicitly requires implementation and review to
run in the four existing Pi panes, active dispatch verification, closing the
retired Codex pane after handoff, and attention to long contexts. Preserve a
checkpoint around 80 assistant turns. On more than 100 turns, interruption,
connection failure or 429, preserve the session and worktree, issue `/new`,
restore `newapi/gpt-6.1-sol` with thinking `max`, and redispatch the complete
owned task. After three failed redispatches caused by concurrency/rate limits,
switch only the affected Pi to `newapi/deepseek-v4.1-flash`; the next new task
starts on sol again. A submitted prompt is not proof of execution: inspect live
state and actual tool/output progress. Root retains Git and CI coordination.

The user's original Pi rules explicitly request very long context (600k–900k)
and complete relevant source, callers, interfaces and tests. Preserve that
context; do not impose a supervisor-invented 200k reset threshold. Measure
turns and actual errors, retain useful checkpoints, and recover under the
failure/100-turn rules above. Avoid unrelated log dumps and repeated content
that do not improve task understanding.

Section 0 of the original rules also requires at least 600,000 actual input
plus cache-read tokens before editing, with complete relevant source reloaded
after recovery. Apply that minimum before further edits or final source-review
conclusions. Read complete source in bounded consecutive tool chunks as needed;
do not use cumulative terminal counters, repeated logs, generated output or
dependencies to stand in for the requested source context.

## Ownership and dependency flow

`research/handoff.md` is the ownership and evidence index. The original queue files remain the detailed source requirements. The next implementation dispatch includes the exact active task, worktree, owned files, acceptance tests and the instruction to preserve other agents' edits.

The shared `e2e/web/` authentication/API helpers are a prerequisite for browser cases in multiple feature branches. The helper owner publishes actual exports before consumers integrate; feature owners must not invent incompatible helper interfaces or duplicate setup/login stacks. Browser tests use the real application and admin APIs under the existing isolated test contract.

The root coordinator owns commits, pushes, PR integration, final-head CI checks and release tracking. Reviewers report actionable bugs with paths and line numbers. Existing source DONE reports mean only the named source work is ready for verification.

## Integration contracts

### Key model candidates and draft additions

R19 supersedes the earlier R8 direct-add design. In the existing `MultiKeyModelsEditor`, Fetch from upstream and Fetch from channel replace the current candidate list without selecting or saving models. Add all merges exactly those candidates with explicitly selected draft entries, deduplicating exact IDs; leaving inherited-all mode must not materialize unrelated channel models. Failed, empty, obsolete or cancelled fetches must not expose a different source's candidates. Saving remains explicit.

Keep the existing effective-mapping assistance and R9 Add missing models action: append missing request/source IDs, retain unrelated draft entries, and respect inherited/overlay/replace modes. Stable allocation identity/revision, session, permission and pending-state guards remain. Reuse the existing Button/MultiSelect composition; no shared component or API change is needed.

The candidate slice owns only the leaf editor, its two existing regression suites, existing E2E case and one translation-generator entry. R14-R18 manager addition metadata, pagination and preferences have a separate worktree. Root integrates these with Key Name and independent-concurrency changes, preserving each feature's tests and avoiding whole-file replacement. Root owns hosted verification and source-bound locale artifacts.


- Before consuming a worktree: read status, current HEAD, the owner's handoff and actual diff. Stage only the accepted files.
- Preserve the tests-first sequence already begun on #63. Confirm the failed test identities from run `47974691465` before committing its three pending implementation files; a generic failed job is not sufficient red evidence.
- Main already contains changes not present in older feature bases. Resolve each conflict from both intents and retain existing regression coverage; never project an entire old file over main.
- Frontend changes retain the project's component reuse, i18n and browser acceptance requirements. Billing, authentication and database work load their specific mandatory guidance before implementation/review.
- Database changes require real SQLite, MySQL and PostgreSQL evidence, plus fresh/released-schema repeated-startup checks when the schema changes. Source inspection is not database validation.
- Hosted CI remains the execution venue inherited from the work queue. The takeover performs no local product test/build/format/install command.
- A passing PR does not establish a successful release or deployed version. Record all three observations separately.

## Known integration risks

### Current channel additions

R23–R26 use separate feature worktrees from current main. The display predicate belongs in routing/catalog/option reads, including selected-ID hydration; it must not silently change the shared relay eligibility contract. Existing general-log dropdown search is already bounded and must be reused. Playground currently materializes every channel/model at mount, so investigate bounded lazy reads and selected-channel hydration with current identity/group/permissions and AbortSignal before adding any cache. Preserve authoritative eligibility errors and avoid partial successful catalogs.

For log Key labels, use the selected stable allocation snapshot, never reconstruct a Key from a reordered index or add one database request per log/card. Name/Remark remain non-secret administrator metadata; old logs without metadata retain their numeric indicator. Reuse the current card and bounded text/tooltip composition.

For optional models, remove the form's minimum-length rule and distinguish omitted update data from an explicit empty string in the channel update request. The atomic update, abilities refresh, audit and cache path must persist the empty list together; unrelated fields retain their existing patch semantics. No new wildcard routing mode or database schema is required.

Independent implementers own disjoint feature trees. Root integrates reviewed slices, runs source-bound hosted checks, and records measured performance rather than substituting pagination bounds for latency evidence.

### Frozen R23–R26 contracts — 2026-12-09 pF

- Keep legacy `GET /pg/channels` and its full-model array response. Add `GET /pg/channels/options?group=G&page_size=30&cursor=N&keyword=K` with `data:{items:[{id,name}],next_cursor:number|null,has_more:boolean}`. Cursor is the last examined ID, ordered descending; each read examines at most 200 visible enabled channels plus one lookahead. Empty items with `has_more:true` is a continuation. Page size is 1–100; first request omits cursor. Selected hydration uses separate `GET /pg/channels/selected?group=G&channel_id=N` returning exact eligible `{id,name,models}` or null. Preserve session-only administrator/channel-read/group guards and authoritative errors. Ordinary users keep user model/group APIs.
- Existing administrative channel options retain pagination/hydration shape; filter hidden in both paths. `include_models=false` selects only ID/name and returns an empty models array. Price synchronization `/ratio_sync/channels` is included in hidden candidate filtering, preserving presets and actual sync behavior. Hide success cancels stale option/hydration reads, clears old data, then refetches active queries, including `upstream-channels`.
- Console route projections retain canonical full order and overlay only visible edits. Hidden saved positions and overrides survive save/reset/unhide; visibility participates in stale-revision rejection. Shared relay candidate readers remain unchanged.
- R25 log snapshots use the selected allocation's already-loaded Name/Remark by stable EntryID. Administrator metadata fields are `key_entry_id` (decimal int64 string), `key_name`, and `key_remark`. Display the first nonempty original string Name → Remark → existing numeric index, including a single Key with metadata. Index-only old logs retain the numeric fallback; no index remapping or database lookup. Desktop/mobile feature composition preserves layout and exposes the full value through existing Tooltip/Dialog/CopyButton controls.
- R26 includes the narrow atomic publication change needed to persist explicit empty models, both frontend payload transformers, and the same models-required predicate in the configuration-ready indicator. Omitted/null updates retain established behavior; explicit empty strings clear models and abilities consistently with the published cache and audit transaction.
- Existing suites are released and committed before implementation. Root must capture named failing Actions assertions, then authorize production changes. Runtime performance claims require actual hosted measurements.

The old notes report GitHub artifact-download TLS failures; diagnose the actual download when needed and use available CI evidence without changing system proxy configuration. Pi panes show upstream connection failures; distinguish a stopped request from completed work before recovery. The old watcher can repeatedly send continuation prompts, so establish one named owner before starting any replacement monitor.

The raw-log work has two separate blockers: absent browser helpers and an old locale-authoring instruction conflict. Resolve it against the current i18n skill and session authorization when that slice is scheduled; do not silently omit translations or widen into unrelated locale changes.

## Rollback and preservation

Do not reset shared worktrees, delete uncommitted files or force-push inherited branches. Preserve obsolete unique branch commits with archive tags before branch cleanup. Move verified retired worktrees with `git worktree move` into the recycle directory, checking resolved source/destination paths first. Revert an accepted feature through a reviewed Git change when needed; do not perform production data rollback as part of this task.

## R27 — identical effective group model presentation

Compose the existing ChannelGroupModels feature component with resolveGroupModelVisibility. Partition its effective, deduplicated model lists by exact model membership; the existing resolver already emits channel model order. Preserve the resolver and stored settings. Reuse GroupBadge for constituent group names, and the existing translated All label when multiple configured groups collapse into one bucket. Keep bucket order by the first constituent group. Empty effective sets form an ordinary distinct bucket and retain the existing empty rendering. Keep the current bounded list/grid composition, allowing group badges to wrap. No shared UI component changes are required.

Extend the existing channel-details-drawer unit suite and the existing channel-hidden browser suite to exercise all-identical, one-different, several-equivalent, all-distinct, whitelist order/duplicates, empty/public-private and single-group behavior. Hosted browser acceptance covers actual drawer models and group labels at desktop/320/375px with screenshots and geometry assertions. No new suite or locale key is planned.
