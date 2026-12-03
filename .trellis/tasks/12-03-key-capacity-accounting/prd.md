# Add independent Key identity, access and capacity controls

## Goal

Plan Key names, groups, explicit mapping mode, concurrency and billing multiplier semantics

## Requirements

- Key name is independent from remark and survives stable allocation revisions/reorder.
- Per-Key group access replaces unconditional channel inheritance; user billing group stays separate from routing authorization.
- Copy channel mapping JSON for inheritance in the Key editor. Explicitly clearing JSON means no mapping; retain compatibility for old inherit/overlay records via an explicit mode.
- Key concurrency is enforced by stable allocation across nodes, retries and streams. Management rows and channel detail cards display current/limit for each Key.
- Confirmed 2026-12-03: channel 0 remains unlimited. Key unset/0 inherits the channel shared pool; positive Key limits are strict independent pools. Preserve the user's additive example: shared channel pool 3 plus explicit Key pool 3 gives total 6. An unlimited shared pool stays unlimited when a Key has a finite cap.
- Confirmed 2026-12-03: Key multiplier affects channel/Key cost and budget ONLY; user debit remains unchanged. Default multiplier preserves existing cost accounting.

## Acceptance Criteria

- [ ] Hosted SQLite/MySQL/PostgreSQL fresh and latest-release upgrade startup twice preserves IDs/revisions/protocol/mapping/remark/ownership/groups/budget/audit.
- [ ] Atomic cross-node Key admission, queued grants, same-channel alternate Keys, cancellation, timeout, WS/SSE and idempotent release obey limits.
- [ ] Independent cost calculation freezes Key multiplier per attempt/task; pre-reservation, retry, settlement, adjustments and refunds use that factor while user billing remains unchanged.
- [ ] Seven-language UI and hosted format/type/lint/full affected tests pass.

## Notes

- Current implementation has only a shared channel ceiling and budgets record the user's same fee. Do not inject the cost factor into user PriceData/OtherRatios. Full billing.md read is mandatory.
- Design still needs exact access and cost snapshot/migration details before source ownership is assigned. Preserve legacy no-override behavior. E: only; no local validation/DB/build/install/probe/format, new worktrees/backups/deletion. Root owns Git/PR/hosted checks.
