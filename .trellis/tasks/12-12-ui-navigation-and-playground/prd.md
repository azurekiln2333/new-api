# UI — Sidebar Navigation, Log Page Consistency & Playground Polish

Category: **UI** (frontend-only, single PR) | Priority: **P2** (queued for Team 3 `wAC:pY` after existing PRs land; never displaces P0 `12-08-long-context-cpu`). All checks run in GitHub Actions only.

## Requirements

### 1. Sidebar navigation cleanup (`web/src/hooks/use-sidebar-data.ts`)
- **S1. Hide `/access` ("Access configuration") and drop its redundant group.** Remove the `chat` navGroup whose title and second item both rendered as `Access configuration`, hide `/access` from sidebar navigation, and place **Playground** (`/playground`) cleanly inside **General** (preserving Playground disable flags).
- **S2. Promote "Service status" to a top-level flat sidebar group.** Remove `Service status` as a collapsible submenu inside `General` and render it as its own top-level `navGroups` section (`id: 'service-status'`, `title: t('Service status')`) with flat items: `Official status` (`/service-status`) and `Channel fingerprint` (`/service-status/fingerprint`).
- Update `web/src/hooks/__tests__/sidebar-config.test.tsx`.
- **S3. Keep Sidebar Modules settings in sync (`use-sidebar-config.ts`, `maintenance/sidebar-modules-section.tsx`).**
  - Update `DEFAULT_SIDEBAR_MODULES`, `URL_TO_CONFIG_MAP`, and the Admin Sidebar Modules settings UI so hiding `/access` removes the obsolete `chat.chat` ("Access configuration") toggle and moving `Playground` into `General` prevents a disabled legacy `chat.enabled` flag from accidentally hiding `Playground` (migrate/compat cleanly for existing saved configs). Keep `service-status` visibility toggle mapped cleanly to the new top-level `Service status` group.

### 2. Drawing Logs & Task Logs consistency (`web/src/features/usage-logs/index.tsx:124-162`)
- **N1. Remove redundant in-page top tabs.** Sidebar already lists `/usage-logs/drawing` (`Drawing Logs`) and `/usage-logs/task` (`Task Logs`) separately, matching `Usage Logs`, `Error Monitor`, and `Audit Logs`. Remove `showTaskSwitcher` / the top `Drawing Logs | Task Logs` tab bar and set the page title directly from `SECTION_META[activeCategory]` so each route renders its own title cleanly.

### 3. Playground UX polish (`web/src/features/playground/`)
- **P1. Merge top creation actions (`conversation-panel.tsx:56-77`).** Replace the two stacked full-width buttons (`New project` + `New chat`) with a single compact row / split control combining `New chat`, `New project`, and `Import chats` (accessible on desktop and 375px mobile).
- **P2. Create a chat directly inside a project (`conversation-list.tsx:230-297`, `use-playground-state.ts:339-353`).** Add a `+` button on every project header row (and in its `…` menu). Extend `createConversation(projectId?: string | null)` so clicking `+` on a project expands it, creates and activates a new conversation directly under `projectId` (never silently returning an unrelated ungrouped empty chat), and focuses the composer.
- **P3. Export as `.zip` archive & add Import (`.zip` + legacy `.json`) (`session-export.ts`).**
  - Project export and multi-select export download a `.zip` archive (`manifest.json` + one `.json` per conversation preserving messages, model, parameters, timestamps, project membership; safe against zip-slip/invalid filenames).
  - Add Import supporting both `.zip` and legacy `.json`, validating size/schema, generating non-colliding IDs, restoring project grouping safely without clobbering existing chats, with clear error toasts.
- **P4. Fix Web Search button active highlight (`playground-input-tools.tsx:149-158`).** Remove hardcoded `text-muted-foreground hover:bg-muted/70` masking `variant='secondary'` when `config.web_search === true`; apply a clear primary/accent active highlight preserved on hover in both light and dark themes.

## Acceptance Criteria

- [ ] Sidebar hides `/access`, drops the redundant group, puts `Playground` in `General`, and renders `Service status` as a flat top-level group.
- [ ] `/usage-logs/drawing` and `/usage-logs/task` have no redundant in-page top tab bar and display their own titles.
- [ ] Playground merges top creation actions, supports `+` per-project new chat, exports `.zip`, imports `.zip` and `.json`, and shows unmistakable active feedback on the Web Search button.
- [ ] All UI strings updated across all 7 locales; Vitest + Playwright (1440 + 375, light + dark) pass in GitHub Actions.
