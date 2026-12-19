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

## 2026-12-17 source-bound audit evidence

- The original root cause and fix are recorded in `50d23b1c2`: the Playground disabled its selector until the model-catalog query finished; desktop catalogs were clipped by a fixed panel with no scroll owner; the mobile sheet could exceed short viewports. The Playground uses `/api/user/models?group=...` for ordinary group choices, and `/pg/channels/options` then `/pg/channels/selected` for administrator-pinned channel choices (`web/src/features/playground/api.ts`, `hooks/use-playground-options.ts`). No local latency measurement is claimed.
- The fix is present at baseline `8c72298c4`: the selector remains openable while `isLoadingModels`, renders the loading state, sorts a fresh copy of the full eligible model array, and bounds desktop/mobile scroll regions.
- Existing coverage is in `web/src/components/model-group-selector/__tests__/sorting.test.tsx` / `layout.test.ts`; the T8 slice strengthens the same-mounted loading-to-ready and 80-model selection regression. `e2e/web/tests/playground-suite.spec.ts` verifies a real 80-model channel catalog at desktop/mobile, list scrolling, viewport bounds, choosing the final model and subsequent search.
- No new UI string or i18n key was introduced; `Loading...`, `Search models...`, and existing model labels are already represented across all seven locale files.
- Unit/E2E tests have not been run locally per pi-rules. Final hosted frontend checks on the combined SHA remain required.
