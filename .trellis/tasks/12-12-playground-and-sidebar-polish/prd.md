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

## Acceptance Criteria

- [ ] Sidebar hides `/access`, removes the redundant `Access configuration` group, places `Playground` in `General`, and renders `Service status` as a flat top-level group (`Official status`, `Channel fingerprint`).
- [ ] Playground sidebar header merges `New chat`, `New project`, and `Import` into a compact single-row control.
- [ ] Clicking `+` on any Playground project creates and activates a new conversation directly under that project (and expands the project).
- [ ] Project export and multi-select export produce a valid `.zip` archive; importing both `.zip` and legacy `.json` restores conversations, parameters, and project grouping safely without clobbering existing chats.
- [ ] Web Search toggle shows clear, immediate active visual feedback in both light and dark themes (including while hovered).
- [ ] All new/modified UI strings are added across all 7 frontend locales (`en`, `zh`, `zh-TW`, `fr`, `ja`, `ru`, `vi`) using `useTranslation()` and existing shared components (`web/AGENTS.md` + `shadcn-ui` skill).
- [ ] Vitest unit/component tests and Playwright coverage (desktop 1440 + mobile 375, light + dark) pass in GitHub Actions.
