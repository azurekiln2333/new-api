# P3 overview wallet summary

## Goal

P3 overview wallet summary

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P3 overview wallet summary

## User requirement

Brief 2026-12-04: “概览页右侧钱包块（剩余额度、近 24 小时消耗、可用时长）：去掉跳转钱包，数据保留。”

## Acceptance criteria

- Remaining quota, recent 24-hour consumption and available duration remain visible.
- Only the wallet navigation action is removed.
- Other overview cards, wallet page and data sources remain unchanged.
- Focused test confirms values render and no wallet navigation control exists.
- Hosted frontend checks pass on the exact pushed SHA; no local build/test.
