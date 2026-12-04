# Design: per-model channel routing priority

## 1. Data model

New table `model_channel_priorities` (struct `ModelChannelPriority`, new file `model/model_channel_priority.go`):

| Column | Type | Notes |
| --- | --- | --- |
| `scope_key` | char(64), PK | lowercase ASCII hex SHA-256 of the exact model/group scope |
| `model` | varchar(255) | exact spelling, same width as `abilities.model`; display and in-memory index only |
| `group_name` | varchar(64) | exact spelling; `""` = all groups; display and in-memory index only. Do NOT name it `group` (reserved word). |
| `channel_id` | int, PK, index | existing channel identity; `autoIncrement:false` |
| `priority` | bigint, not null | |
| `updated_at` | bigint | |

- Add it to the `DB.AutoMigrate(...)` list in `model/main.go`, next to `&Ability{}`. The migration is additive only, with no data migration.
- Do not add a boolean column or a `default:` tag that relies on zero values.
- The primary key is `(scope_key, channel_id)`; keep a separate `channel_id` index for deletion cleanup. One Go helper computes `scope_key` from an unambiguous byte-length-prefixed encoding of the exact model bytes followed by the exact group bytes, without trimming, case folding or normalization. Every read, write, reset and DB-mode lookup uses that helper. The lowercase ASCII hex digest keeps exact identities distinct under supported MySQL case-insensitive collations without dialect-specific casts or `COLLATE` clauses. Clients continue to send model/group; the server computes the digest.
- `model` and `group_name` are ordinary columns for display and in-memory index construction. Never use either in a WHERE equality predicate against this table. Validate stored exact model/group bytes against the requested scope before accepting rows for a digest.
- GORM skips zero-value struct conditions. Use explicit digest predicates, e.g. `Where("scope_key = ?", scopeKey)`, never a struct condition containing an empty group. The digest of group `""` identifies exactly the all-groups scope, not all rows.
- Priority values use the same int64 range as channel priority (`maxSortablePriority`).

## 2. Resolution rule

`effective(group, routedModel, ch)` = `rows[routedModel][group][ch.Id]` if present, else `rows[routedModel][""][ch.Id]` if present, else `ch.GetPriority()`.

- `routedModel` is the key that produced the candidate list: the exact model, or `ratio_setting.RoutingMatchModelName(model)` when the exact list was empty (same branch the code takes today).
- `group` is the concrete group being routed. `auto` has already been expanded by `service.CacheGetRandomSatisfiedChannel`/`GetRequestAutoGroups` before model code is reached; nothing changes there.

## 3. Read path

### Memory cache mode

- Package-level index `modelChannelPriorityIndex map[string]map[string]map[int]int64` (model → group → channel → priority), guarded by `channelSyncLock`. Both model and group keys are exact Go strings; no case folding is applied.
- `InitChannelCache` loads all rows before taking the lock. It publishes them in the same locked section as `group2model2channels`, so the existing generation check also covers the index. If the load fails, log it and keep the previous index; the rest of the reload continues.
- On the first load, a failed override read uses an empty index and still publishes the channel snapshot. Slave nodes do not run AutoMigrate and can start before the master creates this table during a rolling deployment. Missing or unavailable override storage must not prevent ordinary channel routing or later channel-cache reloads.
- Helper `effectiveChannelPriorityLocked(group, routedModel string, ch *Channel) int64`, to be called with `channelSyncLock` held (read or write).
- `GetRandomSatisfiedChannel`: remember which model key produced `channels`. Replace all three `channel.GetPriority()` uses (unique tiers, target tier filter) with the helper.
- `GetUntriedSatisfiedChannel` memory branch: same replacement.
- The `group2model2channels` slice order stays as is (sorted by channel priority). The sort order is not a routing contract: tiers are recomputed from priority on every request. Reviewer H must confirm no consumer depends on the slice order.

### DB mode (`MemoryCacheEnabled=false`)

- `GetChannel` (`model/ability.go`) and the `GetUntriedSatisfiedChannel` DB branch load the overrides in one query using `scope_key IN (key(routedModel, group), key(routedModel, ""))`, with both keys produced by the shared helper. Select the exact model/group text as well and validate it against its requested scope before using the row. Then compute tiers from the effective values in Go, instead of from `ability.Priority` directly.
- Existing behavior with no rows stays identical, including the `weight + 10` DB-mode weighting.
- Existing DB routing candidate selection in `ability.go` and `channel_constraint.go` is unchanged, including its current MySQL collation behavior. Exact Go filtering of abilities belongs only to the new management candidate/list APIs. This task does not change the `abilities` schema.
- If loading overrides fails, log the failure and continue this request with no overrides, using channel priority. Do not fail `GetChannel` or `GetUntriedSatisfiedChannel` because the override table is absent or its read fails.

### Unchanged on purpose

These paths ignore model priority, and their behavior must not change:

- `GetUserBoundChannel` (user-bound keys)
- Affinity
- Pinned channel
- Plugin-credential sort (`model/channel_plugin_credential.go`)
- Publication sort (`channel_publication.go`)
- Dead `getPriority`/`getChannelQuery`

## 4. Write path (`model/model_channel_priority.go`)

Scope = (model, group), where group `""` means all groups.

- **Candidates of a scope:** all abilities rows for `model`, enabled and disabled, distinct `channel_id`. For a group scope, only rows with that group, using `commonGroupCol` for the reserved word. MySQL equality can return case variants, so filter retrieved abilities in Go by exact model and, for a concrete scope, exact group before deriving candidates. Build model/group listings with exact Go strings as well. A group scope must be a group that exists for that model; `auto` is rejected with `ErrModelPriorityInvalid`. Do not add dialect-specific binary casts or collation clauses.
- **Order view (`GetModelChannelPriorityOrder(model, group)`):** for each candidate, return channel id, name, type, status, weight, channel priority, all-groups override (nullable), group override (nullable), effective priority and source. Sort by effective priority desc, then id asc. Revision = sha256 over model, group and every (channel_id, channel priority, all-groups override, group override) in id order.
  - For all groups, the revision includes every candidate's channel priority and all-groups override; it excludes concrete-group overrides.
  - For a concrete group, the revision includes every candidate's channel priority, all-groups override and this group's override. Both scopes include channel priority even when an explicit override currently takes precedence.
- **Reorder (`ReorderModelChannelPriority(move)`):** same move shape as `ChannelPriorityMove` (revision, id, target_id, position before/after/same, preview, restore).
  - Take `channelPublicationLock`.
  - In a tx: lock the candidate channel rows ordered by id with `lockForUpdate(tx)`, skipped on preview, exactly like channel priority. Use these authoritative locked rows for channel values. Load the overrides using the shared helper's digests for `""` and the group, validating their stored exact text. Mutating operations also use `lockForUpdate(tx)` for the override read after acquiring channel locks, so MySQL REPEATABLE READ uses a current read even if candidate discovery established an earlier snapshot. Preview reads remain non-locking. Recompute the revision; if it differs, return `ErrModelPriorityConflict`.
  - Build items using the effective priority of this scope and reuse `planChannelPriorityMove` unchanged.
  - **Materialize:** write an explicit row for every candidate in the scope, not just the moved one, so channel-priority edits no longer reorder this scope (R5).
  - Materialization freezes the candidates present in this edit. A channel added to the scope afterward has no scope row and follows the normal fallback rule until the next edit of that model/scope. No separate active-scope marker or automatic materialization on channel creation is introduced.
  - Restore is tri-state per channel: nil means delete the row, a value means upsert. Changes report previous and new stored scope values, both nullable, so the UI can undo to "no override". Include every materialized row-state change, including nil-to-value when its effective priority did not change; the planner's effective-value changes alone are insufficient. Restore validates and restores these nullable row states without rematerializing deleted overrides.
  - Write via delete-then-insert for the scope's affected `(scope_key, channel_id)` keys inside the tx. Upsert syntax differs by dialect; delete+insert is portable. Retain the exact model/group spelling in every inserted row.
- **Reset (`ResetModelChannelPriority(model, group, revision)`):** same lock and revision check, then delete by the shared helper's `scope_key` only. Reset never uses model/group text equality.
- **After commit:**
  - Publish the committed rows for the changed digest into that exact model/group entry of the in-memory index under `channelSyncLock`, preserving every other scope. Do not read or replace scopes through model text equality.
  - `BumpChannelCacheGeneration()` so an in-flight full reload that read old rows is discarded.
  - `BumpSyncTopic(SyncTopicChannels)` so other nodes reload.
  - Do not invalidate pricing or the task alias view; they do not read priority. Reviewer H must confirm this against `publishChannelPriorityOrder`.
- **Errors (English console message keys, translated by all seven frontend locales):**
  - `ErrModelPriorityConflict` "Model priorities changed. Refresh and try again."
  - `ErrModelPriorityInvalid` "Invalid model priority move"
  - Reuse the range error "Channel priority is outside the sortable range".

## 5. Cleanup on channel delete

- `BatchDeleteChannels` and `(*Channel).Delete()` delete `model_channel_priorities` rows for the ids in the same transaction that deletes abilities.
- `DeleteDisabledChannel` and `DeleteChannelByStatus` use a transaction. First select the channel IDs matching the existing deletion predicate with `lockForUpdate(tx)`, then delete override rows and channel rows for that exact ID set in the same transaction. Preserve the existing channel-selection semantics. Do not repeat a status predicate for two independent deletes, and do not delete channels before a separate best-effort orphan cleanup.
- All four model deletion operations hold `channelPublicationLock` across their transaction and post-commit priority-index publication. After a successful commit, remove the deleted ID set from every model/group entry under `channelSyncLock` and bump the cache generation. A failed transaction does not publish. This is required even when the controller later reloads channels: an override-read failure deliberately preserves the previous index, so a full reload alone would leave deleted IDs available for ID reuse. Preserve the publication-lock then cache-lock order and existing controller channel-cache behavior.
- Stale rows for a model or group the channel no longer serves are harmless (never a candidate). Read/reset accept a scope with no current candidates only when that exact scope already has persisted rows; the order returns empty items and a revision bound to the retained scope rows. A prior candidate-bearing revision conflicts. Reorder still requires current candidates; arbitrary unknown scopes remain invalid. Reset removes the retained exact scope. The catalog stays abilities-derived; for an existing model, the UI includes persisted override scopes alongside current groups so an obsolete group can be reset. A wholly absent model remains outside the catalog and can be reset through the exact-scope API.

## 6. API (`controller/model_channel_priority.go`, routes in `router/channel-router.go`)

Same group and middleware as `/priority/order`. Admin auth plus `handlePermissionRoute`: `authz.ChannelRead` for GET, `authz.ChannelWrite` for POST.

| Method | Path | Body / query | Returns |
| --- | --- | --- | --- |
| GET | `/api/channel/model_priority/models` | — | models with channel_count, groups, override_scopes |
| GET | `/api/channel/model_priority/order` | `model`, `group` (empty = all groups) | revision + items |
| POST | `/api/channel/model_priority/reorder` | move (same shape as channel priority) | revision + items + changes |
| POST | `/api/channel/model_priority/reset` | `model`, `group`, `revision` | revision + items |

JSON only through `common.Marshal/Unmarshal/DecodeJson`. No secrets in responses (no keys, no channel settings).

### Frozen integration signatures

- `ModelChannelPriority` fields: `ScopeKey string`, `Model string`, `GroupName string`, `ChannelId int`, `Priority int64`, `UpdatedAt int64`. Use GORM's normal table naming so test prefixes apply; do not add a literal `TableName()` override.
- One private `modelChannelPriorityScopeKey(modelName, group string) string` computes SHA-256 over an unsigned 64-bit big-endian byte length followed by model bytes, then the same length encoding followed by group bytes; return lowercase hex. No second exported digest implementation or alternate encoding.
- `ModelChannelPriorityItem`: `ID int` (`id`), `Name string`, `Type int`, `Status int`, `Weight uint`, `ChannelPriority int64` (`channel_priority`), `AllGroupsPriority *int64` (`all_groups_priority`), `GroupPriority *int64` (`group_priority`), `EffectivePriority int64` (`effective_priority`), `Source string` (`source`: `group`, `all_groups`, `channel`). Ordinary fields use their lowercase JSON names; nullable overrides are explicitly null when absent.
- `ModelChannelPriorityChange`: `ID int` (`id`), `Previous *int64` (`previous`), `Priority *int64` (`priority`). No `omitempty` on nullable states.
- `ModelChannelPriorityOrder`: `Model string` (`model`), `Group string` (`group`), `Revision string` (`revision`), `Items []ModelChannelPriorityItem` (`items`), `Changes []ModelChannelPriorityChange` (`changes`). Return arrays rather than null for empty lists.
- `ModelChannelPriorityMove`: `Model string`, `Group string`, `Revision string`, `ID int`, `TargetID int`, `Position string`, `Preview bool`, `Restore []ModelChannelPriorityChange`, with JSON names `model`, `group`, `revision`, `id`, `target_id`, `position`, `preview`, `restore` respectively. Match the existing channel move's treatment of absent versus present restore requests.
- `ModelChannelPriorityModel`: `Model string` (`model`), `ChannelCount int` (`channel_count`), `Groups []string` (`groups`), `OverrideScopes []string` (`override_scopes`). The all-groups override scope is the empty string. Listing is the complete existing abilities-derived model catalog, without a new pagination contract.
- Public operations: `GetModelChannelPriorityModels() ([]ModelChannelPriorityModel, error)`, `GetModelChannelPriorityOrder(modelName, group string) (ModelChannelPriorityOrder, error)`, `ReorderModelChannelPriority(move ModelChannelPriorityMove) (ModelChannelPriorityOrder, error)`, `ResetModelChannelPriority(modelName, group, revision string) (ModelChannelPriorityOrder, error)`.
- B integration helpers: `loadModelChannelPriorityIndex() (map[string]map[string]map[int]int64, error)`; `effectiveChannelPriorityLocked(group, routedModel string, ch *Channel) int64`; `loadModelChannelPriorityOverrides(modelName, group string) (map[int]int64, error)` returns only resolved explicit priorities by channel ID, so callers retain their existing base priority when an ID is absent; `pruneModelChannelPriorityTx(tx *gorm.DB, channelIDs []int) error` deletes only through the supplied transaction and does not publish cache or sync.
- `publishModelChannelPriorityDeletion(channelIDs []int)` is the shared post-commit removal hook implemented by A and called by B with `channelPublicationLock` held. It takes `channelSyncLock`, removes only the supplied IDs from all index scopes, bumps the cache generation before unlocking, and leaves the existing channel snapshot removal/reload to its current caller.
- New sentinel errors are `ErrModelPriorityConflict` and `ErrModelPriorityInvalid`. Reuse `ErrChannelPriorityRange`; do not introduce a renamed range error. Controllers use the existing console `common.ApiErrorT` convention for these known errors and send the two new strings to G for frontend translations; no unused backend YAML entries.
- Discover candidate IDs before acquiring their deterministic ordered channel locks. Channel values used for the revision come from the locked rows, then overrides use a locking current read. Restore accepts only IDs in the current candidate set, validates stored nullable values, and changes only listed IDs. A stale candidate set changes the revision; restore does not introduce rows for arbitrary or removed channel IDs. Materialization replaces only current candidate keys; unrelated stale rows remain until reset.

## 7. Frontend

- New section `priority` in `web/src/features/models/section-registry.tsx`. This uses the existing `/models/$section` route; do not add a route file, and do not hand-edit `routeTree.gen.ts`.
- The section must also be rendered by `web/src/features/models/index.tsx`; F owns that file. E owns the `ModelTabCategory` union in `types.ts` and coordinates its addition with F.
- API and types live in `web/src/features/models/` (follow how vendors and deployments are structured).
- UI: a group selector above expandable model rows. A concrete group filters the model catalog through exact `groups` membership; expanding a row mounts that model/group's existing order editor. Keep model search for long catalogs and use existing shared accordion/collapsible components. Do not introduce another page or route.
  - Compact channel cards show name, ID, current concurrency / limit, type, status, weight, effective priority and source. Channel fallback and model overrides use the same order endpoint. Separate priority tiers with arrows; same-tier cards are weighted peers, not a guaranteed sequential retry chain. Disabled cards stay visibly disabled and outside the dispatchable chain.
  - Reuse `useChannelConcurrency` and the channel concurrency presentation/formatting. It batches IDs (maximum 200 per request), samples every five seconds and pauses background polling. Mount polling only for the expanded visible model. `current:null` means unknown, `limit:null` means unlimited; never coerce either to zero. Keep the sample scope and stale state available to the user.
  - All-groups remains an override editing scope, not a claim of one concrete group's actual route. Preserve the existing obsolete-scope reset contract through clearly identified scope management without adding inaccessible models to a concrete group's routable list.
  - Switching group or auth identity unmounts old editors, undo state and confirmations, aborts old reads, and blocks delayed results from replacing the current view. Preserve existing query identity, revision and cancellation contracts.
  - Cards retain drag and keyboard reorder, Undo, Reset and conflict/refetch behavior. Radius follows existing theme tokens and shared cards.
  - Reuse the channel priority components and helpers from `web/src/features/channels/components/channel-priority-*` and `lib/channel-priority-order.ts`. Extract to a shared location only if needed; do not copy-paste.
  - Existing channel priority ordering and interactions remain unchanged. If shared presentation or gesture helpers need the model page's ascending-ID tie order, add a compatible explicit option whose default preserves the existing channel page behavior.
  - Undo last move, reset scope with a confirm dialog, conflict error toast plus refetch.
- Gating: hide the tab without channel read permission; disable writes without channel write.
- Channel priority guide: add one line saying model priority overrides channel priority for the models that have it.
- G exclusively owns this copy change in `web/src/features/channels/components/channel-priority-guide.tsx`; F must not edit that file as part of a shared extraction.
- i18n: flat English keys, all 7 locales, plain wording.

## 8. Tests (hosted only)

- `model/channel_priority_test.go` (extend):
  - Routing resolution in memory mode and DB mode: the user's A/B example, group vs all-groups, the no-override regression, retry tiers, the normalized-name fallback, untried exclusion.
  - Missing override table on a slave/startup path: cache reload still publishes channels with the previous index or an initially empty index; DB routing still uses channel priority. Cover `GetChannel` and `GetUntriedSatisfiedChannel` fallback without changing existing weights or retry behavior.
  - Later-added candidates follow channel priority until the next scope edit; scope revisions include candidate channel priorities and only the applicable override levels.
- `TestModelChannelPriorityDatabaseMatrix` (new function in the same file; uses the existing DSN env pattern and table prefix):
  - Migrate twice, materialize, stale revision conflict, restore tri-state (including newly materialized rows whose effective value stayed the same), reset scope isolation (`""` vs a group), prune on all four delete paths, the `""` zero-value pitfall, and length-prefix separation of model/group byte pairs. Use deterministic transaction barriers to cover a MySQL REPEATABLE READ snapshot created before waiting on candidate locks; after the competing edit commits, the stale revision must conflict without overwriting it.
  - At the override-table level, the same channel has separate `Model-X` and `model-x` scope-key rows: both coexist and reset independently. Cover group spellings that differ only in case as well on all three engines, retaining the two-start migration assertions.
  - In memory mode, exact map candidates prove that model/group case variants apply their own priorities. MySQL DB-mode case-variant tests preserve the existing abilities behavior; name and document that boundary explicitly. Do not seed impossible case-variant composite abilities keys under a case-insensitive collation or change the abilities schema to satisfy the fixture.
- CI: change the ci.yml selector at the `TestChannelPriorityDatabaseMatrix` line to `'^(TestChannelPriorityDatabaseMatrix|TestModelChannelPriorityDatabaseMatrix)$'`. Make sure `.github/scripts/released_migration_probe.go` sees the new table after upgrade.
- Frontend: one new test file `web/src/features/models/__tests__/model-priority.test.tsx`.
  - Extend that same suite for group-filtered model expansion, fallback versus override order, tied tiers, disabled cards, actual concurrency/unknown/unlimited/stale samples, group-switch cancellation, permissions and existing undo/reset/stale-revision behavior. Reuse existing concurrency fixtures rather than introducing another backend sampling API.

## 9. Rollback

- The feature is additive. Reverting the code leaves an unused table, which is harmless.
- With zero rows, routing is identical to today. Emergency off: reset scopes from the UI, or `DELETE FROM model_channel_priorities` (the admin's choice; never done by agents on prod).
