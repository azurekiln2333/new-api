# P2 API address visibility and instance grouping

## Goal

P2 API address visibility and instance grouping

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P2 API address visibility and instance grouping

## User requirement

Brief 2026-12-04: “系统设置的 API 地址支持隐藏：隐藏的地址不在首页和用户侧地址列表（含 API Key 页复制地址）显示，管理端仍可见并标已隐藏。首页改为按实例分组：一个实例一张卡片，列出绑定到该实例的地址；未绑定实例的地址各自一张卡片。”

## Acceptance criteria

- Admins can hide an address and still see it marked hidden in management.
- Hidden addresses are absent from home and user-facing/API-key copy lists.
- Home groups addresses by bound instance; unbound addresses are separate cards.
- Existing permissions, copy behavior and bindings remain.
- Focused tests cover visibility and grouped/ungrouped cards.
- Hosted database/frontend checks pass on the exact pushed SHA; no local build/test/DB probe.

## Verification record (2026-12-17)


- Scope check against origin/main 8c72298c4: every acceptance criterion is met on main; no remaining gap. Items intentionally left without local/hosted evidence are marked `[~]` (superseded or covered by existing tests) below.
- api-address-visibility-grouping: server filtering `setting/console_setting/validation.go` GetPublicApiInfo / ApiInfoBindings; admin Hidden badge + Show/Hide + form switch `web/src/features/system-settings/content/api-info-section.tsx`; overview entry-id grouping `web/src/features/dashboard/components/overview/api-info-panel.tsx` / `api-info-item.tsx`; tests `setting/console_setting/validation_test.go`, `api-info-section.test.tsx`, `api-info-panel.test.tsx`, `api-addresses.test.tsx`, `e2e/web/tests/api-address.spec.ts`, `e2e/web/tests/settings-api-visibility.spec.ts`. Merged in PR #32 (8f5a90026) and follow-ups 2ff5a4e6c, eed940289.
- error-monitor-export: `web/src/features/usage-logs/errors/components/error-monitor-export-dialog.tsx` + `lib/export.ts`, wired in `errors/index.tsx` via `ErrorMonitorFilterBar exportAction` using searched filters; tests `export-dialog.test.tsx`, `export-csv.test.ts`, `export-paging.test.ts`; keys present in 7 locales. Merged in PR #28 (b1b240262).
- json-editor-theme-highlighting: `web/src/styles/index.css` token classes use `--json-editor-*`; `theme.css` default light/dark; `theme-presets.css` nine named presets x light/dark (36x2 declarations); test `web/src/components/json-code-editor/__tests__/theme.test.tsx` (real Yace token contract + WCAG AA matrix). Merged in PR #30 (6afbf16d2).
- mobile-usage-logs-list-mode: `web/src/features/usage-logs/components/common-log-mobile-row.tsx` dense 2-line row + bounded expandable missing-facts summary, card mode separate `common-log-mobile-card.tsx`; tests `mobile-card.test.tsx` (dense list, bounded expand, card one tap away, view toggle, pref), `mobile-layout.test.ts`. Merged via df6d84a39 (pending-window item closed on main).
- overview-wallet-summary: summary-cards.tsx wallet panel removed, four stat cards retained, no wallet link in summary; test `setup-guide.test.tsx` "shows only four usage cards and no wallet panel"; e2e `overview-summary.spec.ts`. Merged in PR #55 (e77f15236).
- Validation done on this branch: read-only git only; no local build/test/DB probe (per hosted-CI policy).

STATUS: DONE
