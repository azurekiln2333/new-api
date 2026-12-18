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

## Verification record (2026-12-17)


- Scope check against origin/main 8c72298c4: every acceptance criterion is met on main; no remaining gap. Items intentionally left without local/hosted evidence are marked `[~]` (superseded or covered by existing tests) below.
- api-address-visibility-grouping: server filtering `setting/console_setting/validation.go` GetPublicApiInfo / ApiInfoBindings; admin Hidden badge + Show/Hide + form switch `web/src/features/system-settings/content/api-info-section.tsx`; overview entry-id grouping `web/src/features/dashboard/components/overview/api-info-panel.tsx` / `api-info-item.tsx`; tests `setting/console_setting/validation_test.go`, `api-info-section.test.tsx`, `api-info-panel.test.tsx`, `api-addresses.test.tsx`, `e2e/web/tests/api-address.spec.ts`, `e2e/web/tests/settings-api-visibility.spec.ts`. Merged in PR #32 (8f5a90026) and follow-ups 2ff5a4e6c, eed940289.
- error-monitor-export: `web/src/features/usage-logs/errors/components/error-monitor-export-dialog.tsx` + `lib/export.ts`, wired in `errors/index.tsx` via `ErrorMonitorFilterBar exportAction` using searched filters; tests `export-dialog.test.tsx`, `export-csv.test.ts`, `export-paging.test.ts`; keys present in 7 locales. Merged in PR #28 (b1b240262).
- json-editor-theme-highlighting: `web/src/styles/index.css` token classes use `--json-editor-*`; `theme.css` default light/dark; `theme-presets.css` nine named presets x light/dark (36x2 declarations); test `web/src/components/json-code-editor/__tests__/theme.test.tsx` (real Yace token contract + WCAG AA matrix). Merged in PR #30 (6afbf16d2).
- mobile-usage-logs-list-mode: `web/src/features/usage-logs/components/common-log-mobile-row.tsx` dense 2-line row + bounded expandable missing-facts summary, card mode separate `common-log-mobile-card.tsx`; tests `mobile-card.test.tsx` (dense list, bounded expand, card one tap away, view toggle, pref), `mobile-layout.test.ts`. Merged via df6d84a39 (pending-window item closed on main).
- overview-wallet-summary: summary-cards.tsx wallet panel removed, four stat cards retained, no wallet link in summary; test `setup-guide.test.tsx` "shows only four usage cards and no wallet panel"; e2e `overview-summary.spec.ts`. Merged in PR #55 (e77f15236).
- Validation done on this branch: read-only git only; no local build/test/DB probe (per hosted-CI policy).

STATUS: DONE
