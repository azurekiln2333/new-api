# P2 playground session export

## Goal

P2 playground session export

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P2 playground session export

## User requirement

Brief 2026-12-05: “游乐场导出：当前没有任何导出。加：多选会话批量导出、按项目导出整个项目的全部会话。导出 JSON（含消息、模型、参数、时间）。”

## Acceptance criteria

- Multi-selected sessions export as one JSON document with messages, model, parameters and timestamps.
- A project-wide export includes all sessions with the same fields.
- Existing selection, navigation and rendering remain.
- Empty projects and partial selection have explicit results.
- Focused tests cover both export paths.
- Hosted frontend checks pass on the exact pushed SHA; no local build/test.
