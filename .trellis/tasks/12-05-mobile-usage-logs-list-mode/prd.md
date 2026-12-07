# P1 mobile usage logs list mode

## Goal

P1 mobile usage logs list mode

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P1 mobile usage logs list mode

## User requirement

Brief 2026-12-05: “手机端通用日志列表模式被擅自改坏：fae102150 把 common-log-mobile-row.tsx、common-log-mobile-card.tsx 改成卡片套卡片、单条占很高、展开重复信息并占满整屏。只改列表模式，卡片模式不动。列表模式在手机上一屏显示尽量多条，每行尽量多放有用信息（时间、模型、渠道、令牌、用量、耗时、状态等），以 79cd2f5c7 的紧凑行为基线。展开只显示行里没有的信息，不重复，高度有限，不占满屏幕。”

## Acceptance criteria

- Card mode is unchanged.
- List mode uses compact 79cd2f5c7 rows and shows time, model, channel, token/usage, duration and status when present.
- Expanded content only shows fields absent from the collapsed row, has bounded height and does not fill the viewport.
- Existing filters, pagination, sorting, export and row actions remain available.
- Focused frontend regressions cover list/card separation, density and non-duplicated expansion.
- Hosted frontend checks pass on the exact pushed SHA; no local build/test.
