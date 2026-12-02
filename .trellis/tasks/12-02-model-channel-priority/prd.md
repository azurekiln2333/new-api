# Per-model channel routing priority

## Goal

Channel priority is global per channel. When channels A and B both serve models 1, 2 and 3, the admin cannot make A win for model 2 while B wins for model 1. Add one model routing and priority page: choose a group, expand a model, inspect its channel order and edit that order in place. Model priority and the actual routing view are the same user requirement. Overrides can be set for all groups or for one specific group.

## Background (confirmed in code)

- Routing uses channel priority in three places:
  - `channel.GetPriority()` in the memory cache path (`model/channel_cache.go` `GetRandomSatisfiedChannel`).
  - `channel.GetPriority()` in the retry exclusion path (`model/channel_constraint.go` `GetUntriedSatisfiedChannel`, memory and DB branches).
  - `abilities.priority` in the DB path (`model/ability.go` `GetChannel`). `abilities.priority` is a copy of the channel priority, rewritten by every channel edit and reorder.
- Existing channel drag ordering: `model/channel_priority.go` (revision, preview, commit, restore) and `controller/channel_priority.go`. Routes are `/api/channel/priority/order|reorder`; the frontend is `web/src/features/channels/components/channel-priority-*`.
- Groups: a channel belongs to several groups and can narrow its models per group (`GroupModels`). The token group `auto` expands into concrete groups at request time.

## Requirements

| ID | Contract |
| --- | --- |
| R1 | An admin can order channels for one model. The order applies to routing for that model in every group (scope "All groups"). |
| R2 | An admin can order channels for one model inside one concrete group. A group scope overrides the all-groups scope for that group only. |
| R3 | A candidate channel's effective priority is its group override, else its all-groups override, else its channel priority. Priority tiers, retry tier walking, weights within a tier and the "highest remaining tier" retry exclusion work exactly as today, using the effective value. |
| R4 | Models without any override route exactly as today. Channel priority edits keep working and still affect models without overrides. |
| R5 | Each scope edit gives every current candidate an explicit value, so later channel priority edits do not reorder those candidates. Channels added to that scope afterward follow the ordinary priority fallback until the next scope edit. |
| R6 | Model names match the same way routing does: exact name first, then the `RoutingMatchModelName` fallback. The override applies to whichever model name produced the candidates. |
| R7 | These stay unchanged: user-bound key routing, channel affinity, pinned channel, `auto` group expansion order between groups, enable/disable, weights, tags and multi-key selection. |
| R8 | Concurrency safety: a stale page gets a clear conflict error ("Model priorities changed. Refresh and try again."), so two admins cannot silently overwrite each other. In multi-node setups, other nodes pick up changes through the existing channel sync topic. |
| R9 | Undo the last move, and "Reset this scope", which removes all overrides for one model and scope so it falls back to channel priority. Resetting one scope never touches another scope or another model. |
| R10 | Deleting a channel removes its override rows. A reused channel id never inherits old overrides. |
| R11 | One model routing/priority tab in the Models section. Choose a concrete group first; list models available to that group as expandable rows. Expanding a model shows compact channel cards, with name, ID, live current concurrency / configured limit, effective priority and its source. Without an applicable model override, show the existing channel-priority order; with overrides, show the effective model-priority tiers. Arrows connect successive tiers; equal-priority channels share a weighted candidate tier. Keep drag/keyboard editing, undo and reset on this page. Disabled channels are visibly disabled and are not presented as dispatchable. The tab is admin-only and hidden without channel read permission; writes need channel write permission. All-groups override editing remains available and is identified as a configuration scope. |
| R12 | Supports SQLite, MySQL >= 5.7.8 and PostgreSQL >= 9.6. The migration is additive only. Fresh install, upgrade from the latest release and running startup twice all pass. |
| R13 | All new UI and error strings exist in all 7 locales (en, zh, zh-TW, fr, ja, ru, vi), in plain wording without hedging. |

## Acceptance criteria

- [ ] The user's example works. A and B both serve models 1 and 2. With overrides, model 2 routes to A first and model 1 routes to B first, in both memory-cache mode and DB mode.
- [ ] Group override beats all-groups override, which beats channel priority, verified per group. A request in group G1 is unaffected by a G2 override.
- [ ] Models with no override: routing results match the previous code for the same fixture (regression test).
- [ ] Retry: tier order follows effective priority, and `GetUntriedSatisfiedChannel` picks the highest remaining effective tier.
- [ ] The normalized-name fallback uses the fallback name's override.
- [ ] A stale revision returns the conflict error and writes nothing. Undo restores the exact previous values, including "no override".
- [ ] Reset deletes only the given model and scope. `""` (all groups) and a concrete group never collide.
- [ ] Every channel delete path (single, batch, delete-disabled, delete-by-status) leaves no override rows for the deleted ids.
- [ ] The real SQLite/MySQL/PostgreSQL matrix and the released-migration probe pass on GitHub Actions for the final SHA, with migration run twice. No local build or test.
- [ ] Frontend: the tab renders, reorders, shows the conflict error, and supports undo and reset. Channel-permission gating works, and all 7 locales are complete.
- [ ] The same page switches groups, filters model rows to the selected group's catalog, and expands each model into channel cards. Tests cover both the fallback channel order and overridden order, equal-priority tiers, names/IDs and real concurrency values.
- [ ] Concurrency uses the existing sampled channel endpoint. Unknown readings render as unknown; unlimited limits render as unlimited. Neither becomes a fabricated 0. Changing group or identity clears old expanded data, cancels old requests and cannot show the previous group's routes.
- [ ] This task is not complete with only the original model-picker/sortable-list UI. The expanded route-card view is part of PR #22 acceptance.

## Out of scope

Per-token or per-user priority, cross-group ordering for `auto`, weight overrides, changes to channel priority semantics, and billing.
