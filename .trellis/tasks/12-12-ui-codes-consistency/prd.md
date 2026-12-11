# UI — Redemption Codes & Invitation Codes Consistency

Category: **UI** (frontend-only, single PR) | Priority: **P2** (queued for Team 3 `wAC:pY`). All builds/tests/Playwright run in GitHub Actions only.

## Source

User, 2026-12-12: "邀请码和兑换码为什么不能保持一致 兑换码已使用UI会变灰色 邀请码不会 检查一下UI的一致性 两个的UI特点对齐合并好".

## Verified Discrepancies Between `redemption-codes` and `invitation-codes`

1. **Used / Disabled / Expired row dimming missing on Invitation Codes**:
   - `redemption-codes/components/redemptions-table.tsx:58-63, 292-295` applies `DISABLED_ROW_DESKTOP` / `DISABLED_ROW_MOBILE` to any row that is not enabled (used/disabled) or is expired.
   - `invitation-codes/index.tsx:457, 466` renders used (`status === 3`), disabled (`status === 2`), and expired rows with the exact same visual prominence as active unused rows.
2. **Status column presentation**:
   - `redemption-codes` renders color-coded `StatusBadge` (`success` for active/unused, `neutral` for used/disabled, warning/muted for expired).
   - `invitation-codes/index.tsx:257-267` renders bare plain text (`t('Used')`, `t('Unused')`, etc.) without `StatusBadge`.
3. **Row actions, header toolbar, bulk actions, mobile list, and details dialog**:
   - `redemption-codes` has inline quick row actions + overflow menu, dedicated `RedemptionsPrimaryButtons`, `RedemptionsMobileList`, and structured details dialog.
   - `invitation-codes` is a single-file implementation with everything buried inside the overflow menu and mismatched styling/spacing/placeholders compared with `redemption-codes`.

## Requirements

- **C1. Shared code-row visual state & dimming.** Extract/reuse the shared inactive-row helper (`used` / `disabled` / `expired` -> `DISABLED_ROW_DESKTOP` / `DISABLED_ROW_MOBILE`) so both Redemption Codes and Invitation Codes dim used, disabled, and expired rows identically on desktop and mobile.
- **C2. Unified `StatusBadge` styling.** Render Invitation Codes status using the exact same `StatusBadge` component and variant mapping as Redemption Codes (`Unused`/active -> `success`, `Used`/`Disabled` -> `neutral`, `Expired` -> consistent expired badge tone).
- **C3. Align row actions, primary toolbar, bulk actions, details dialog, and mobile card list.** Audit and align all visual & interaction affordances across both pages (inline quick toggle/edit/copy actions + menu, consistent header primary buttons including create/clean-invalid/export history, consistent bulk action bar, consistent masked code display, consistent empty placeholders, consistent mobile card layout, and consistent details dialog layout). Keep each feature's domain-specific fields (redemption kind/quota/plan vs invitation code fields) intact while unifying shared UI patterns/components so there is zero drift.

## Acceptance Criteria

- [ ] Used, disabled, and expired rows dim identically in both Redemption Codes and Invitation Codes on desktop and mobile.
- [ ] Both pages use `StatusBadge` with aligned colors/variants and aligned row actions, toolbars, bulk actions, mobile cards, and details dialogs.
- [ ] Shared UI helpers/components are reused (`web/AGENTS.md`) rather than duplicated.
- [ ] All 7 locales updated; Vitest + Playwright (1440 + 375, light + dark) pass in GitHub Actions.
