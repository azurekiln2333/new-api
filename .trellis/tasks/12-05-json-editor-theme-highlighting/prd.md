# P2 JSON editor theme highlighting

## Goal

P2 JSON editor theme highlighting

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P2 JSON editor theme highlighting

## User requirement

Brief 2026-12-04: “渠道编辑里所有 JSON 代码框（参数覆盖、请求头覆盖、模型映射等），在蓝色主题下字段高亮颜色太浅看不清。按主题调整语法高亮配色，浅色/深色/各主题色都要清晰。”

## Acceptance criteria

- Parameter, header and mapping JSON editors use theme-aware syntax colors.
- Names and values remain readable in light, dark and blue/theme variants.
- Editing, validation, cursor and selection behavior remain.
- Focused visual/component tests cover supported themes.
- Hosted frontend checks pass on the exact pushed SHA; no local build/test.
