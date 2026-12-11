# Misc — Console UX & Settings Improvements (Key Import, API Address Toggle, Usage Auto-Refresh, Settings Cleanup & Group Levels)

Category: **Misc** (mostly frontend + small backend `GroupDescriptions` option in `options` KV table, no schema migration) | Priority: **P2** (queued for Team 3 `wAC:pY`). All checks run in GitHub Actions only.

## Requirements

### 1. API Keys unified Import Configuration dialog (`web/src/features/keys/`)
- **K1. Consolidate all imports into the outer Import button (`data-table-row-actions.tsx`).** Repurpose the outer `ArrowRightLeft` icon button into the unified **Import configuration** dialog trigger and remove the buried `… -> Chat` submenu (moving CherryStudio, FluentRead, NextChat, and all configured presets into the unified dialog alongside CC Switch).
- **K2. Clean non-duplicate hierarchy (`dialogs/cc-switch-dialog.tsx` -> unified import dialog).**
  - Top dropdown labeled **Import target** (`导入目标`) — lists `CC Switch` plus every configured client preset (e.g., `CherryStudio`, `FluentRead`). Never repeat "Client / Client" (`客户端 / 客户端`).
  - When **CC Switch** is selected: show a second dropdown labeled **Target application** (`目标应用`) covering all 14 apps supported by CC Switch's `ccswitch://v1/import?resource=provider` (`D:/MyNewProjects/MyAgentManager/.tmp/cc-switch-src/cc-switch/src-tauri/src/deeplink/parser.rs` & `provider.rs`): `Claude Code` (`claude`), `Codex` (`codex`), `Gemini CLI` (`gemini`), `Claude Desktop` (`claude-desktop`), `Antigravity CLI` (`agy`), `Grok Build` (`grokbuild`), `OpenCode` (`opencode`), `OpenClaw` (`openclaw`), `Hermes` (`hermes`), `Pi` (`pi`), `MiniMax Code` (`mcode`), `Kimi` (`kimi`), `DeepSeek Harness` (`dsh`), `OMP` (`omp`). Follow each app's exact `endpoint`, `apiFormat`, and required-model rules from `provider.rs`.
  - Default provider name: **`{siteName}_{keyName}`** (`system_name` + `apiKey.name`, clean fallback if either is empty) — remove hardcoded `My Claude` / `My Codex` / `My Gemini`.
  - Note: CC Switch deeplink currently supports single `model` and no `resource=universal` yet; keep structure extensible for future universal/multi-model support.
  - When any other configured client (`CherryStudio`, `FluentRead`, etc.) is selected: show only the single **Import target** dropdown with 1-click import/open action.
  - **Settings preservation**: keep Admin System Settings -> Content -> Chat Settings (`content/chat-settings-section.tsx`) intact as the single configuration source for these client presets even after `/access` is hidden from the sidebar; update its descriptive copy to reference the API Keys Import dialog instead of the hidden Access page.

### 2. API Addresses 1-click hide/show & dialog cleanup (`web/src/features/system-settings/content/api-info-section.tsx`)
- **A1. Single inline Hide / Show toggle button — NO confirmation dialog (`:550-560`).** Add one `EyeOff`/`Eye` icon button directly beside the Edit pencil button; click to hide, click again to show, persisting immediately with loading guard and toast feedback (never open a confirmation dialog).
- **A2. Add/Edit dialog cleanup (`:595-758`).**
  - Move the visibility switch to **row 1** and rename its label from "屏蔽"/"Hidden" to clear **Show / Hide** wording while preserving `hidden` boolean semantics.
  - Place **API URL** on **row 2**.
  - Remove `<FormDescription>` `'Visual indicator color for the API card'` (`:751-753`, `"API 卡的可视指示器颜色"`).
  - Remove `<FormDescription>` `'Bind this API domain to a system instance. One instance can serve multiple domains.'` (`:691-695`, `"将此 API 域名绑定到一个系统实例。一个实例可服务多个域名。"`).

### 3. Usage Logs optional auto-refresh (`web/src/features/usage-logs/`)
- **L1. Optional interval selector (`common-logs-header-actions.tsx`, `usage-logs/index.tsx`).** Add compact auto-refresh dropdown beside manual refresh: **Off (default)** / **1 min** / **5 min** (persisted in `localStorage`, subtle active indicator).
- **L2. Strict performance guards.** Default **Off**; immediately pause in background tabs (`refetchIntervalInBackground: false`); pause on `page > 1` or when a details dialog is open; silent background refetch (`keepPreviousData`, no skeleton flash or scroll jump, `AbortSignal` cancellation, never stack polls).
- **L3. Lightweight CSS-only new-row transition.** Animate only newly arrived rows on page-1 refresh (capped at ~20 rows; never on initial load, page switch, or filter change) with GPU-composited opacity/subtle highlight fade respecting `prefers-reduced-motion: reduce`, in both desktop table and mobile card/row views.

### 4. Relocate "Show the referral card in Wallet" out of Basic Auth (`basic-auth-section.tsx` -> `billing/` / `quota-settings-section.tsx`)
- **M1. Move `AffiliateCardEnabled` from Basic Authentication to Billing / Quota settings.** Currently `Show the referral card in Wallet` (`web/src/features/system-settings/auth/basic-auth-section.tsx:211`) sits under Basic Authentication even though it is purely a Wallet/Referral display toggle (not an auth setting). Move it to the Billing / Quota settings section (`web/src/features/system-settings/billing/` & `general/quota-settings-section.tsx`) right alongside the referral reward settings (`QuotaForInviter` / `QuotaForInvitee`), keeping the exact same backend option key `AffiliateCardEnabled` and updating affected tests (`basic-auth-settings.test.tsx`).

### 5. System Settings Auth & Security reorganization (`auth/section-registry.tsx`, `security/section-registry.tsx`)
- **M2a. Merge all 3 OAuth pages into ONE unified `OAuth` page.** Combine `oauth` (`OAuth Integrations`), `oauth-domains` (`OAuth login domains`), and `custom-oauth` (`Custom OAuth`) in `web/src/features/system-settings/auth/section-registry.tsx` into a single `OAuth` section (clean stacked sections or in-page tabs), keeping route redirects from `/system-settings/auth/oauth-domains` and `/system-settings/auth/custom-oauth` to `/system-settings/auth/oauth` so old bookmarks never 404.
- **M2b. Move `Bot Protection` (Turnstile) from Authentication to Security.** Move `bot-protection` out of `web/src/features/system-settings/auth/section-registry.tsx` into the existing `web/src/features/system-settings/security/section-registry.tsx` (`Rate Limiting`, `SSRF Protection`, `Token Limits`, `Bot Protection`), keeping a redirect from `/system-settings/auth/bot-protection` to `/system-settings/security/bot-protection`. Authentication (`auth`) then cleanly contains only `Basic Authentication`, unified `OAuth`, and `Passkey Authentication`.

### 6. Group Settings: Decouple Descriptions, Merge Levels into Pricing Groups & Rename Tab (`setting/user_usable_group.go`, `service/group.go`, `model/option.go`, `web/src/features/system-settings/models/`)
- **M3a. Decouple group descriptions from `UserUsableGroups` (`GroupDescriptions`).**
  - Backend: add a dedicated `GroupDescriptions` option (`map[string]string` in `setting/user_usable_group.go` & `model/option.go`, matching the `GroupLevels` option lifecycle — no DB schema change needed). In `setting.GetUsableGroupDescription(group)` and `service.ResolveUserUsableGroups`, read `GroupDescriptions[group]` first and fall back to `userUsableGroups[group]` (backward compatible for existing configs), so non-global / level-inherited / special-rule / own groups all display admin-configured descriptions instead of raw group keys.
  - Frontend (`group-ratio-visual-editor.tsx:731-750`, `:1401-1410`): keep the `Description` input **always editable** regardless of whether `User selectable` is checked, and show non-empty descriptions in the Group Details drawer regardless of `detail.selectable`. Clarify the `User selectable` column label/tooltip so its global-visibility role (`Global default visible` / `全站默认可见`) is unambiguous.
- **M3b. Merge Group Levels into `Pricing groups` table with `1, 2, 3...` ordering and Up/Down arrows.**
  - Add a **Level (`等级`)** column immediately **before `Group name`** showing sequential levels `1, 2, 3, 4, 5, 6...` (higher number = higher level, matching `service/group.go:31-35` where `candidateLevel <= level` inherits same and lower levels; `auto` cannot have a level per `ParseGroupLevels` and renders `-`).
  - Auto-sort pricing group rows by level ascending (`1, 2, 3...`, keeping `auto` outside level numbering).
  - In the Actions column beside the Details (`Info`) and Delete buttons, add **`ChevronUp` / `ChevronDown`** reorder buttons matching `api-info-section.tsx:534-545`. Clicking up/down moves the group, re-indexes sequential levels `1..N`, and saves `GroupLevels` in the unified group-settings save flow (disable reorder arrows for `auto`, boundary rows, and while search filtering is active; preserve compatibility when loading legacy `GroupLevels` values).
- **M3c. Rename `Group visibility` tab to `Special usable group rules` and remove redundant blocks.**
  - Rename the `visibility` tab in `group-ratio-visual-editor.tsx:364` from `Group visibility` to **`Special usable group rules`** (`特殊可用分组规则`).
  - Remove `GroupLevelsEditor` and the `"Global manual grants: ... Edit User selectable in Pricing groups to change this list."` notice (`group-special-usable-editor.tsx:67-260`) so the tab cleanly holds only `GroupSpecialUsableRulesEditor`.

### 7. Close the 2 remaining raw upstream error leaks (`controller/relay.go`)
- **M4. Sanitize upstream error text on non-plugin Task & Midjourney responses while preserving HTTP status codes.**
  - **`respondTaskError` (`controller/relay.go:1647-1654`)**: For non-local upstream task errors (`!taskErr.LocalError`), route through `service.PrepareSafeClientError` so raw upstream `taskErr.Message` never leaks to the client while keeping the upstream HTTP status code (and preserving existing local/request-plugin validation messages and admin/internal logs).
  - **`RelayMidjourney` (`controller/relay.go:946-958`)**: Stop returning raw upstream `mjErr.Description` / `mjErr.Result` prose directly to the client; project upstream errors through `service.PrepareSafeClientError` while keeping the HTTP status code and internal error logging intact.
  - Add focused Go unit tests verifying raw upstream prose is never leaked to clients on either path while HTTP status codes are preserved.

## Acceptance Criteria

- [ ] API Keys row drops `… -> Chat` submenu; unified Import dialog has distinct labels (`Import target` / `Target application`), all 14 CC Switch apps with `{siteName}_{keyName}` default, and single-dropdown 1-click import for CherryStudio and other presets.
- [ ] API Addresses table has a 1-click no-confirm Hide/Show button; dialog has Show/Hide on row 1, API URL on row 2, and removes both redundant description lines.
- [ ] Usage Logs supports optional auto-refresh (`Off` / `1 min` / `5 min`) with background-tab/pagination/dialog pause guards and CSS-only new-row transitions.
- [ ] `Show the referral card in Wallet` (`AffiliateCardEnabled`) is moved out of Basic Authentication into Billing / Quota settings alongside `QuotaForInviter`/`QuotaForInvitee` with tests updated.
- [ ] OAuth (`oauth`, `oauth-domains`, `custom-oauth`) is merged into one unified page under Authentication with old route redirects; `Bot Protection` is moved into Security with redirect from `/system-settings/auth/bot-protection`.
- [ ] `GroupDescriptions` is decoupled from `UserUsableGroups` (backend + frontend, backward-compatible fallback); group descriptions stay editable even when `User selectable` is unchecked and render for level-inherited groups.
- [ ] `Pricing groups` table displays sequential `1..N` level order before `Group name`, auto-sorts by level, and supports `ChevronUp`/`ChevronDown` reordering beside the Details button; `Group visibility` tab is renamed to `Special usable group rules` with the old `GroupLevelsEditor` and global-manual-grants callout removed.
- [ ] Non-plugin `respondTaskError` and `RelayMidjourney` route upstream errors through `service.PrepareSafeClientError` (no raw upstream text leaked to client, HTTP status preserved) with regression tests.
- [ ] All 7 locales updated; Go backend unit tests + Vitest + Playwright (1440 + 375, light + dark) pass in GitHub Actions.
