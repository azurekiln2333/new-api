# Add independent Key identity, access and capacity controls

## Goal

Plan Key names, groups, explicit mapping mode, concurrency and billing multiplier semantics

## Requirements

- Key name is independent from remark and survives stable allocation revisions/reorder.
- Per-Key group access replaces unconditional channel inheritance; user billing group stays separate from routing authorization.
- Copy channel mapping JSON for inheritance in the Key editor. Explicitly clearing JSON means no mapping; retain compatibility for old inherit/overlay records via an explicit mode.
- Key concurrency is enforced by stable allocation across nodes, retries and streams. Management rows and channel detail cards display current/limit for each Key.
- Updated by the user on 2026-12-04: channel 0 remains unlimited. Only an unset/inherited Key uses the channel shared pool. An explicit Key 0 is unlimited and bypasses the channel cap; a positive Key limit is a strict independent pool and also bypasses the shared cap. Preserve shared channel pool 3 plus independent Key pool 3 giving total 6. Any eligible explicitly unlimited Key makes the channel's aggregate capacity unlimited. Preserve unset versus zero through storage, API, forms and migration.
- Confirmed 2026-12-03: Key multiplier affects channel/Key cost and budget ONLY; user debit remains unchanged. Default multiplier preserves existing cost accounting.
- Compatibility decisions adopted by root on 2026-12-03: cost equals the existing final user fee times the attempt/task's frozen Key ratio, including existing attributed tool fees; this is configured cost accounting, not an upstream invoice. Default ratio is 1; explicit finite nonnegative 0 is valid. Existing Channel.UsedQuota and user usage/log totals retain their user-charge basis.
- Public Key empty Groups inherits channel groups. Explicit Key Groups must be a subset of channel groups and additionally restrict public/bound Keys. Empty Groups preserves existing bound-user grants; do not retroactively narrow those grants or change the user's billing group.
- Cost totals follow existing ledger activation; saving a ratio does not activate accounting. UI shows whether cost accounting is active. Without Redis capacity scope is instance; strict cross-node enforcement requires the existing shared coordinator.
- Stable allocation ID, not credential text or array position, owns Key policy, concurrency and cost identity. Old tasks/holds without a cost snapshot retain ratio 1, including later refunds.

## Acceptance Criteria

- [ ] Hosted SQLite/MySQL/PostgreSQL fresh and latest-release upgrade startup twice preserves IDs/revisions/protocol/mapping/remark/ownership/groups/budget/audit.
- [ ] Atomic cross-node Key admission, queued grants, same-channel alternate Keys, cancellation, timeout, WS/SSE and idempotent release obey limits.
- [ ] Independent cost calculation freezes Key multiplier per attempt/task; pre-reservation, retry, settlement, adjustments and refunds use that factor while user billing remains unchanged.
- [ ] Explicit empty replacement mapping survives save/reload/channel-map edits; existing inherit/overlay rows keep their behavior. Name, Remark and group policy remain independent through reorder/clone/dedup.
- [ ] Shared/independent pool transitions, cap reductions, stale grants and lost telemetry cannot create uncounted live work. Zero-cost operations retain identity/idempotency and do not spend exhausted positive-cost budgets.
- [ ] Seven-language UI and hosted format/type/lint/full affected tests pass.

## Notes

- Current implementation has only a shared channel ceiling and budgets record the user's same fee. Do not inject the cost factor into user PriceData/OtherRatios. Full billing.md read is mandatory.
- `design.md` specifies adopted access/cost contracts, frozen dual-amount storage, queue/lease semantics and migration gates. `implement.md` contains the exact A-H ownership draft and sequential file handoff. No further product approval is requested; root reviews technical contracts and releases source ownership. Task status remains planning until that release.
- Preserve legacy no-override behavior. E: only; no local validation/DB/build/install/probe/format, new worktrees/backups/deletion. Root owns Git/PR/hosted checks.
