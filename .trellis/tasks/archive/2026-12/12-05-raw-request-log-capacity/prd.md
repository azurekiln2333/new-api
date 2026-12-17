# P1 raw request log capacity retention

## Goal

P1 raw request log capacity retention

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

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
