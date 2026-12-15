# P1 error monitor export

## Goal

P1 error monitor export

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P1 error monitor export

## User requirement

Brief 2026-12-05: “错误监控页导出：页面 26e3ac6f5 新建时没有导出，web/src/features/usage-logs/errors/ 里没有任何导出代码；通用日志的导出（ExportLogsDialog，common-logs-filter-bar.tsx:715）还在。给错误监控页加导出，按当前筛选条件导出。”

## Acceptance criteria

- Error monitor exposes export using current filters and time range.
- Reuse ExportLogsDialog/export contract where compatible.
- Existing filtering, pagination, details and list behavior remain.
- Export rows match the active error-monitor query.
- Focused tests cover filter propagation and invocation.
- New source keys exist in all seven locales.
- Hosted frontend checks pass on the exact pushed SHA; no local build/test.
