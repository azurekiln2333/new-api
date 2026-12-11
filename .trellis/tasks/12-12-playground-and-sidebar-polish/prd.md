# Sidebar Navigation & Playground UX Polish

## Source

User, 2026-12-12:
- "游乐场 新建项目 项目创建完为什么不支持在项目直接创建会话 加号都没有"
- "游乐场为什么只做导出没做导入"
- "还有 项目导出不应该是导出一个压缩包将所有会话压缩起来吗"
- "然后新建会话和新建项目的按钮能不能合并一下"
- "然后联网搜索做了怎么按钮按了很迟钝"
- "感觉 接入配置这一页没有用 直接隐藏掉吧 跟key的导入是重复的 / 游乐场归在接入配置这一类也不对吧"
- "那个服务状态改成独立一类就是 服务状态 -> 官方状态 / 渠道指纹，而不是归类在常规里面折叠起来"
- "key页面 要导入得到二级菜单 再到聊天 干脆全部都做进外面这个导入的图标按钮弹出来的弹窗 然后在上面一个下拉框选择导入的对象 然后把配置好客户端列出来 导入CCSwitch Claude Codex Gemini没问题 名称默认填充 站点名称_Key名称 不要什么Codex 然后 现在ccswitch有那个统一服务商 还有其他客户端的配置 D:\MyNewProjects\MyAgentManager\.tmp\cc-switch-src\cc-switch 你看看能不能全部做一下在ccswitch下面在放一个下拉菜单 直接选一键导入 ... 两个客户端重复了"
- "API地址设置页 为什么没有快捷隐藏API的按钮 还要点那支笔进去在点屏蔽再点确认"
- "隐藏一个按钮 点击隐藏点击显示不要给我二次确认对话框 ... 对话框里面 屏蔽改成显示或隐藏 放在第一行 第二行APIURL ... API 卡的可视指示器颜色 这一行删掉 ... 将此 API 域名绑定到一个系统实例。一个实例可服务多个域名。 这个也删掉"
- "通用日志 我静止不动他不会自动刷新 能不能跟ccswitch一样 可选择性的 自动刷新 1分钟 5分钟 刷新一次 自动刷新列表 新条目加一加过度动画啥的 性能一定要优化"

Priority: **P2** (queued for Team 3 `wAC:pY` after existing PR slots clear; must not displace P0 `12-08-long-context-cpu`). Frontend-only single PR; all builds/tests/Playwright run in GitHub Actions only (no local execution).

## Requirements

### Part 1 — Sidebar navigation cleanup (`web/src/hooks/use-sidebar-data.ts`)
- **S1. Hide duplicate "Access configuration" (`/access`) and remove its redundant group.** Remove the `chat` navGroup whose title and second item both rendered as `Access configuration`, hide `/access` from sidebar navigation (API Keys import covers client setup), and place **Playground** (`/playground`) cleanly inside the **General** group. Keep existing Playground disable/visibility flags working.
- **S2. Promote "Service status" to a top-level flat sidebar group.** Remove `Service status` as a collapsible submenu inside `General` and create its own top-level `navGroups` section (`id: 'service-status'`, `title: t('Service status')`) with flat direct items:
  - `Official status` (`/service-status`)
  - `Channel fingerprint` (`/service-status/fingerprint`)
- Update `web/src/hooks/__tests__/sidebar-config.test.tsx` to cover the new sidebar structure and disabled-Playground edge cases.

### Part 2 — Playground sidebar & project workflow (`web/src/features/playground/`)
- **P1. Merge top creation actions.** In `conversation-panel.tsx`, replace the two stacked full-width buttons (`New project` + `New chat`) with a single compact action row / split control (e.g., primary `+ New chat` button paired with compact action/dropdown for `New project` and `Import chats`), reclaiming sidebar vertical space while staying accessible on desktop and 375px mobile drawers.
- **P2. Create a chat directly inside a project.** Add a `+` action button right on each project header row in `conversation-list.tsx` (and in its `…` menu for keyboard/mobile accessibility). Extend `createConversation(projectId?: string | null)` in `use-playground-state.ts` so clicking `+` on a project expands that project if collapsed, creates a new active conversation directly assigned to `projectId` (do not silently return an unrelated ungrouped empty conversation), and focuses the chat composer.
- **P3. Export as `.zip` archive & add Import (`.zip` + `.json`).**
  - Update `lib/conversation/session-export.ts` so project export and multi-selected session export download a `.zip` archive containing a `manifest.json` (export version, timestamp, projects metadata, conversation index) plus one `.json` file per conversation (preserving messages, model, parameters, timestamps, and project membership). Keep single/empty edge cases clean and safe against zip-slip / invalid filenames.
  - Implement session import accepting **both** the new `.zip` archive and legacy flat `.json` export files. Validate file size and schema before mutating storage, generate non-colliding IDs (or match/create projects cleanly without overwriting existing chats), surface clear error toasts for malformed/empty files, and persist into the existing Playground storage layer.
- **P4. Fix Playground Web Search button active feedback.** In `components/input/playground-input-tools.tsx:149-158`, fix the Globe / Search toggle styling where hardcoded `text-muted-foreground hover:bg-muted/70` masked the `secondary` active state (making clicks look unresponsive while hovered). Give `config.web_search === true` an unmistakable active highlight (primary/accent tint, clear contrast in both light and dark themes, preserved on hover, and clear tooltip/aria-pressed feedback).

### Part 3 — API Keys unified Import Configuration dialog (`web/src/features/keys/`)
- **K1. Consolidate all client imports into the outer Import icon button dialog.** In `components/data-table-row-actions.tsx`, repurpose the outer `ArrowRightLeft` icon button into the single unified **Import configuration** dialog trigger, and remove the buried `… -> Chat` submenu (moving all configured chat presets like CherryStudio, FluentRead, NextChat, etc. into the unified dialog alongside CC Switch).
- **K2. Clean non-duplicate hierarchy in the unified dialog (`components/dialogs/cc-switch-dialog.tsx` → unified import dialog).**
  - Top select label: **Import target** (`导入目标`) — lists `CC Switch` plus every configured client preset (e.g. `CherryStudio`, `FluentRead`, etc.). Never repeat the same label twice (never "客户端 / 客户端").
  - When **CC Switch** is selected: show a second dropdown labeled **Target application** (`目标应用`) covering all 14 apps supported by CC Switch's `ccswitch://v1/import?resource=provider` parser (`D:/MyNewProjects/MyAgentManager/.tmp/cc-switch-src/cc-switch/src-tauri/src/deeplink/parser.rs` & `provider.rs`): `Claude Code` (`claude`), `Codex` (`codex`), `Gemini CLI` (`gemini`), `Claude Desktop` (`claude-desktop`), `Antigravity CLI` (`agy`), `Grok Build` (`grokbuild`), `OpenCode` (`opencode`), `OpenClaw` (`openclaw`), `Hermes` (`hermes`), `Pi` (`pi`), `MiniMax Code` (`mcode`), `Kimi` (`kimi`), `DeepSeek Harness` (`dsh`), `OMP` (`omp`). Follow each app's exact `endpoint`, `apiFormat`, and required-model rules from `provider.rs` (e.g. `pi`/`mcode`/`kimi`/`dsh`/`omp` require `model`; `claude`/`claude-desktop` support optional `model`/`haikuModel`/`sonnetModel`/`opusModel`).
  - Default provider name: **`{siteName}_{keyName}`** (using `system_name` + `apiKey.name`, falling back cleanly when either is empty) — remove hardcoded `My Claude` / `My Codex` / `My Gemini`.
  - Note: CC Switch's current deeplink protocol supports only `provider`/`prompt`/`mcp`/`skill` with a single `model` param (no `resource=universal` or multi-model list yet); design the target selector cleanly so universal provider / multi-model can be plugged in once CC Switch adds protocol support.
  - When any other configured client (e.g. `CherryStudio`, `FluentRead`) is selected: show only the single **Import target** dropdown (no redundant second dropdown or CC Switch fields), with one-click action to open/send the resolved key.

### Part 4 — API Addresses quick hide/show toggle & dialog cleanup (`web/src/features/system-settings/content/api-info-section.tsx`)
- **A1. One-click Hide / Show row button (no confirmation dialog).** On the System Settings -> API Addresses table (`api-info-section.tsx:550-560`), add one single inline `EyeOff` / `Eye` quick-toggle icon button directly beside the Edit pencil button: click to hide, click again to show, **with NO confirmation dialog** (immediately persists the toggled `hidden` flag with loading guard and toast feedback).
- **A2. Edit/Add API Address dialog cleanup (`api-info-section.tsx:595-758`).**
  - Move the visibility toggle to the **1st row** of the form and rename its label from "屏蔽"/"Hidden" to a clear **Show / Hide** visibility label (e.g., `Visible` / `显示` when enabled or clear `显示`/`隐藏` state label; keep stored `hidden` boolean semantics intact).
  - Place **API URL** on the **2nd row** immediately below the visibility switch.
  - Remove the `<FormDescription>` helper text `'Visual indicator color for the API card'` (`api-info-section.tsx:751-753`, `"API 卡的可视指示器颜色"`).
  - Remove the `<FormDescription>` helper text `'Bind this API domain to a system instance. One instance can serve multiple domains.'` (`api-info-section.tsx:691-695`, `"将此 API 域名绑定到一个系统实例。一个实例可服务多个域名。"`).

### Part 5 — Usage Logs optional auto-refresh with performance-first transitions (`web/src/features/usage-logs/`)
- **L1. Optional Auto-Refresh selector (`common-logs-header-actions.tsx` & `usage-logs/index.tsx`).** Add a compact auto-refresh interval control beside the manual refresh button with choices: **Off (default)**, **1 min**, **5 min** (persisted in `localStorage`, with a subtle active indicator when enabled).
- **L2. Strict performance guards (both 2C2G server & browser).**
  - Default **Off** so idle browsers never poll the server unrequested.
  - Immediately pause polling when the browser tab is hidden (`refetchIntervalInBackground: false` / `visibilityState !== 'visible'`).
  - Pause/skip auto-polling while the user is browsing historical pages (`page > 1`) or viewing an open details dialog (resume cleanly on page 1 when closed).
  - Use silent background updates (`keepPreviousData`, no full-table loading skeleton flash, no scroll jump) with request cancellation (`AbortSignal`) so polls never overlap or queue up.
- **L3. Lightweight new-entry transition animation.**
  - Track the previously seen top row IDs on the same page-1 filter view and animate **only newly arrived entries** (capped at ~20 rows per refresh; never animate on initial load, page switch, or filter change).
  - Use GPU-composited CSS-only enter/subtle highlight fade (zero JS layout thrashing, works in both desktop table rows and mobile card/row views, respects `prefers-reduced-motion: reduce`).

## Acceptance Criteria

- [ ] Sidebar hides `/access`, removes the redundant `Access configuration` group, places `Playground` in `General`, and renders `Service status` as a flat top-level group (`Official status`, `Channel fingerprint`).
- [ ] Playground sidebar header merges `New chat`, `New project`, and `Import` into a compact single-row control.
- [ ] Clicking `+` on any Playground project creates and activates a new conversation directly under that project (and expands the project).
- [ ] Project export and multi-select export produce a valid `.zip` archive; importing both `.zip` and legacy `.json` restores conversations, parameters, and project grouping safely without clobbering existing chats.
- [ ] Web Search toggle shows clear, immediate active visual feedback in both light and dark themes (including while hovered).
- [ ] API Keys row removes the buried `Chat` submenu and opens the unified Import dialog with distinct labels (`Import target` / `Target application`), all 14 CC Switch apps with `{siteName}_{keyName}` default name, and single-dropdown 1-click import for CherryStudio and other configured clients.
- [ ] API Addresses settings table has a single 1-click inline Hide / Show toggle button with **no confirmation dialog** that immediately persists `hidden` state; the Add/Edit dialog places the Show/Hide switch on row 1, API URL on row 2, and removes both redundant `<FormDescription>` lines (`Visual indicator color for the API card` and `Bind this API domain to a system instance...`).
- [ ] Usage Logs supports optional auto-refresh (`Off` default / `1 min` / `5 min`), pauses in background tabs / `page > 1` / open details dialog without overlapping requests or skeleton flashes, and smoothly highlights only newly arrived rows with CSS-only transitions (`prefers-reduced-motion` safe).
- [ ] All new/modified UI strings are added across all 7 frontend locales (`en`, `zh`, `zh-TW`, `fr`, `ja`, `ru`, `vi`) using `useTranslation()` and existing shared components (`web/AGENTS.md` + `shadcn-ui` skill).
- [ ] Vitest unit/component tests and Playwright coverage (desktop 1440 + mobile 375, light + dark) pass in GitHub Actions.
