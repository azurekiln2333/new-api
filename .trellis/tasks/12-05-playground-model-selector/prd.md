# P1 playground model selector

## Goal

P1 playground model selector

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P1 playground model selector

## User requirement

Brief 2026-12-05: “游乐场模型选择：桌面端下拉长时间灰色加载不出来，列表不全。查清慢在哪个接口、为什么不全，修到打开即可选、模型全部列出。手机端：模型选择弹层半屏白色、显示不全，顶部溢出。修到完整显示、可滚动、不溢出。”

## Acceptance criteria

- Desktop selector opens once model data is available and does not stay disabled.
- Desktop list contains every permitted model without silent truncation or accidental filtering.
- Mobile selector fits the viewport, scrolls within a bounded container and does not overflow at the top.
- Existing selection, search, recent model and request behavior remain.
- Focused tests cover complete rendering, ready transition and mobile overflow/scroll.
- Hosted frontend checks pass on the exact pushed SHA; no local build/test.
