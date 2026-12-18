# P1 raw request log capacity retention

## Goal

P1 raw request log capacity retention

## Requirements

- Keep `log_request_details` limited to the existing client-input allowlist; never add request headers, media bytes or upstream responses as part of capacity management.
- Add an optional maximum retained raw-request capacity (bytes). When exceeded, reclaim the oldest eligible retained content in bounded, resumable, writer-safe passes. Day retention and capacity retention coexist; whichever limit selects a row first may remove it.
- Report measured logical stored content and the configured ceiling honestly in the existing settings surface. Do not label logical payload accounting or reusable database pages as physical disk bytes returned to the OS.
- Keep cleanup idempotent, oldest-first, bounded and safe with live writers, tasks, late publication and independent log stores.
- Do not silently weaken the original physical-disk requirement or silently introduce blocking `VACUUM FULL`, partition drops, or other operationally unsafe reclamation. Any engine policy that does not satisfy the original disk-space promise must be recorded as an acceptance gap for coordinator/user resolution.

## Acceptance Criteria

- [ ] Settings expose the maximum capacity and current measured usage/limit with explicit units and freshness.
- [ ] Capacity reclamation is bounded, resumable, writer/task safe and oldest-first; day retention continues to apply.
- [ ] Tests prove accounting, oldest-first order, retention interaction, repeated-sweep idempotency and protection fences.
- [ ] SQLite, MySQL/InnoDB, PostgreSQL and ClickHouse each meet the originally requested physical-space return contract, or an explicit product decision revises that contract. Logical deletion, reusable-page status or pending ClickHouse parts alone do not pass this criterion.
- [ ] Real hosted engine checks run on the exact final SHA; no local build/test/database probe substitutes for them.

## Audit reconciliation — 2026-12-17

- The implementation distinguishes retained logical payload bytes from allocated database-file space in `model/log_request_capacity.go:14-18` and the settings status.
- Engine behavior currently reports SQLite `reclaimed` after VACUUM/checkpoint, private InnoDB `reclaimed` when table allocation shrinks, shared/general InnoDB `reusable`, PostgreSQL plain VACUUM `reusable`, and ClickHouse `pending_parts`. `model/log_format_test.go:568-742` asserts these distinctions. In particular, PostgreSQL test accepts reuse without OS-level shrink; ClickHouse waits for inactive-part deletion; shared InnoDB cannot promise file return.
- This operationally safe policy does not meet the unchanged original blanket “physical disk below configured cap” acceptance for every log engine. Do not archive the task as fully accepted or change it to VACUUM FULL / partition deletion without coordinator/user decision. Preserve this acceptance gap and the exact state labels in UI/reporting.
- The task's original artifact status remains `planning`; this audit does not claim implementation completion, real engine acceptance, or release.

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P1 raw request log capacity retention

## User requirement

Brief 2026-12-05: “原始请求日志按容量覆写：log_request_details 只存客户端输入字段，不存请求头、媒体、上游响应；清理只按天数，没有容量上限。日志设置里加原始请求日志最大占用空间（可填 3GB / 5GB / 10GB 等），超过后自动删最旧的数据，降回上限以内，持续滚动覆写，不会把磁盘挤爆。必须真正释放磁盘；设置页显示当前占用和上限；与按天保留并存，先触发的生效；不加上游响应记录。”

## Acceptance criteria

- Settings expose a maximum occupied size and show current usage plus limit.
- Capacity cleanup removes oldest data to at or below the limit and coexists with day retention.
- Cleanup is bounded, resumable, concurrent-writer safe and oldest-first.
- SQLite, MySQL/InnoDB, PostgreSQL and ClickHouse use real space reclamation, not DELETE-only claims.
- Existing input allowlist is unchanged and no upstream response capture is added.
- Focused tests cover accounting, cleanup ordering, retention interaction and idempotency.
- Hosted database/frontend checks pass on the exact pushed SHA; no local build/test/DB probe.
