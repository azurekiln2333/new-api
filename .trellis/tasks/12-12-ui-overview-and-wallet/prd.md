# UI — Overview Dashboard & Wallet Visual Alignment

Category: **UI** (with one lightweight 60s cached read-only backend endpoint) | Priority: **P2** (queued for Team 3 `wAC:pY`). All builds/tests/DB checks/Playwright run in GitHub Actions only.

## Requirements

### 1. Overview 4 Summary Cards — Personal vs Site-Wide + Dual Sparkline (`summary-cards.tsx`, `stat-card.tsx`)
- **O1. Balanced Personal vs Site-wide comparison & percentage share.**
  - All 4 cards (`Last 24h usage`, `Last 24h tokens`, `Historical Usage`, `Request Count`) keep the **Personal** number as the primary focal figure.
  - Reuse `StatCard.details` to display a **smaller, muted, visually harmonious** comparison line showing **Site-wide** total + personal **percentage share** (e.g., `全站 $5,991.6 · 占比 12.3%`, safe against divide-by-zero, clean in light & dark themes).
  - Extend `StatCard` with an optional `comparisonSparkline?: number[]` to draw a **dual-series sparkline**: crisp primary curve for **Personal** plus a subtle, thinner/translucent background curve for **Site-wide** (scaled cleanly so the personal trend remains readable when personal << site-wide).
  - **Backend**: add one read-only cached site summary endpoint (60s cache, backed by the single-source durable usage tables `usage_hours`/`usage_channels`/`readUsageDashboard`, verified across SQLite, MySQL, and PostgreSQL). Default site-wide visibility to Admin/Root unless explicitly configured otherwise (single gate in handler + frontend).

### 2. Overview Wide-Screen Layout & API Info Cards (`overview-dashboard.tsx`, `api-info-panel.tsx`, `api-info-item.tsx`)
- **O2. Side-by-side Performance Health & API Info on wide screens (`overview-dashboard.tsx:816-825`).**
  - Place `PerformanceHealthPanel` (admin) and `ApiInfoPanel` side-by-side on one row on wide screens instead of stacking both with `lg:col-span-2`. Fall back to full-width if only one is shown and stack on narrow/mobile screens without squeezing node resource gauges.
- **O3. Default-collapsed routes on all API Info instance cards (`api-info-item.tsx:72`).**
  - Change `const open = openOverride ?? props.entries.length <= 3` to default `false` for all route lists (showing route count cleanly on the toggle) so every instance card starts at uniform height.
- **O4. High-visibility Online vs Offline status (`api-info-item.tsx:252-288`).**
  - Change `Offline` (`失联`, `instance.stale === true`) from amber `warning` to unmistakable **red** (`error`/`destructive` badge + status dot + subtle red card border accent), and pair `Online` with a crisp **green** badge + dot, clearly legible in both light and dark themes.

### 3. Wallet Add-Funds & Check-in Calendar (`wallet/index.tsx`, `checkin-calendar-card.tsx`)
- **W1. Remove redundant check-in rules & footer (`checkin-calendar-card.tsx:469-484`).** Remove `You can only check in once per day` and the 3-bullet list (`Check in daily to receive random quota rewards`, `Rewards will be added directly to your balance`, `Do not repeat check-in; only once per day`).
- **W2. True square calendar day cells (`checkin-calendar-card.tsx:429-444`).** Replace fixed-height `h-9 w-full sm:h-10` day buttons with `aspect-square w-full h-auto` (with clean max calendar width so every cell stays a crisp 1:1 square on desktop and mobile).
- **W3. Equal-height, well-proportioned same-row layout (`wallet/index.tsx:307+`).** Tune the desktop column ratio between `RechargeFormCard` (Add Funds) and `CheckinCalendarCard` (`items-stretch` + balanced column width) so both cards align cleanly in height without squishing the 7-column calendar.

### 4. Console-Wide MD3 Outlined Surface System — Remove Drop Shadows, Use Clean Outlines (`card.tsx`, `styles/index.css`, console primitives & features)
- **M3O1. Material Design 3 Outlined Card & Surface Treatment (console only; leave public marketing homepage `kiln-home.css` untouched).**
  - **`web/src/components/ui/card.tsx:33`**: standardize `Card` to crisp MD3 Outlined styling (`border border-border shadow-none` replacing `ring-1 ring-foreground/10`) with clean, consistent contrast in both light and dark modes.
  - **`web/src/styles/index.css:563-578`**: remove the card hover drop shadow (`box-shadow: 0 4px 12px ...`) and lift; replace with flat MD3 outlined hover feedback (subtle border emphasis / hover surface tint only, zero `box-shadow`).
  - **Console primitives & feature cards (`web/src/components/` & `web/src/features/`)**: strip `shadow-xs` / `shadow-sm` / `shadow-md` / `shadow-lg` / `shadow-xl` / `hover:shadow-*` from console cards, panels, tabs, badges, inputs, sidebar containers, popovers, dropdowns, tooltips, and dialogs — replacing elevation shadows with crisp 1px `border border-border` outlines (using stronger border/surface contrast on floating layers like popovers, dropdowns, tooltips, and dialogs so they remain unmistakably separated from underlying content in both light and dark themes without shadows).

## Acceptance Criteria

- [ ] Overview 4 cards show Personal (primary) + Site-wide (smaller muted row with %) and dual-series sparkline backed by the 60s cached endpoint (SQLite/MySQL/PG verified).
- [ ] Performance Health and API Info sit side-by-side on wide screens; all API Info routes default-collapse to uniform height; Offline is highlighted in red and Online in green.
- [ ] Wallet Check-in removes redundant footer/bullets, renders 1:1 square day cells (verified in Playwright bounding box), and aligns cleanly beside Add Funds on desktop.
- [ ] Console cards, surfaces, inputs, tabs, sidebar, and overlays use flat MD3 outlined 1px borders with drop shadows removed (verified visually & programmatically in light + dark themes at 1440px and 375px; homepage marketing styles untouched).
- [ ] All 7 locales updated; Vitest + Playwright (1440 + 375, light + dark) and backend tests pass in GitHub Actions.
