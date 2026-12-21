# Sub2API Parity Part 1 — Additional Subscription Account-Pool Platforms & Anti-Ban Hardening

Category: **Account Pool Parity** (queued after `12-10-account-pool-channel` lands) | Priority: **P2** | Reference source: `D:/My2KProjects/sub2api` (port behavior to new-api GORM + React 19/Base UI/Tailwind 4; keep LGPL-3.0 notices on ported Go files; all builds, tests, Playwright & 3-DB checks run in GitHub Actions only).

## Goal

Close the remaining credential-import, account-pool platform, and anti-ban gaps between `sub2api` / `CLIProxyAPI (CPA)` and `new-api` (beyond `12-10-account-store`, `12-10-cpa-credentials`, and `12-10-account-pool-channel`) so the user can import all existing credentials and retire `sub2api` / migrate off CPA seamlessly.

## Team 4 Assigned Implementation Slice (2026-12-17)

This worktree executes the existing assignment from `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/team4-lead-guidance.md` for quota pause/resume, scheduling, per-channel account binding controls with one shared dialog reachable from both channel actions and the channel drawer, and actual-attempt account attribution in admin Usage Logs and Error Monitor. Preserve unrelated WIP (none existed at intake); do not expand into CPA import, provider OAuth onboarding, TLS fingerprinting, or client-version sync.

The slice is accepted only when account-pool selection is connected to the real relay attempt path (not only a pure candidate helper), empty/unconfigured pools never fall back to unrelated accounts, and logs identify the account actually attempted. If the existing account-pool relay prerequisite is absent, record it as an explicit integration blocker; do not label candidate-only selection or synthetic log metadata as real traffic evidence.

## Phase 0 — CPA Credential Import Compatibility (can land immediately after PR #97 & PR #101 merge)

Reference source: `E:/MyNewProjects/OriginalProjects/CLIProxyAPI` (`internal/auth/{claude,codex,antigravity,kimi,xai}/token.go`, `internal/api/handlers/management/auth_files_crud.go:32`).

1. **Offline CPA Auth-File Import (same Account Import dialog alongside sub2api JSON)**
   - Accept single CPA auth `.json`, multi-file `.json` batch upload, or a `.zip` archive of CPA auth `.json` files (auto-detecting CPA format vs sub2api `DataPayload` by JSON shape, or explicit format selector).
   - Map each CPA `type` cleanly into `accounts`:
     - `claude` (`ClaudeTokenStorage`): `platform: "anthropic"`, `type: "oauth"`, mapping `access_token`, `refresh_token`, `id_token`, `expired` -> `expires_at`, and preserving `email`, `account_uuid`, `organization_uuid`, `organization_name`, `organization_type`, `rate_limit_tier`, `claude_device_ids` in `name` / `extra`.
     - `codex` (`CodexTokenStorage`): `platform: "openai"`, `type: "oauth"`, mapping `access_token`, `refresh_token`, `id_token`, `account_id`, `expired` -> `expires_at`, and preserving `email`, `plan_type`, `siwc`, `use_siwc` in `name` / `extra`.
     - `gemini` / `gemini-cli` / `antigravity` / `kimi` / `xai` and other CPA auth JSONs: map into corresponding platform + encrypted `credentials` + preserved `extra` metadata (without rejecting unknown platforms; ready for Phase 1 relay).
   - Per-file validation & partial-success reporting (`DataImportResult`-style `account_created`, `account_failed`, `errors[]`) so one malformed file never aborts the batch; strict ZIP bomb / file-size / path-traversal guards.
2. **One-Click Server-Side Import from Connected CPA Management API**
   - In the Accounts page's **CPA** source tab (from `12-10-cpa-credentials`), let root select one or multiple CPA credentials and click **Import to Local Accounts**.
   - Backend fetches raw JSON via CPA's `GET /v0/management/auth-files/download?name=<fileName>` using the encrypted server-side CPA key and feeds it directly into the same CPA importer.
   - **OWASP ASVS security red line**: root-only, audited (`audit_logs` without credential values), strict filename traversal rejection, plaintext tokens NEVER returned to the browser or written to logs, requires fixed `CRYPTO_SECRET` / `SESSION_SECRET`.

## Phase 1 — Additional Subscription Account-Pool Platforms & Unified OAuth Login Flows

Extend the `account_pool` channel architecture (`12-10-account-store` + `12-10-account-pool-channel`) AND introduce a **shared server-side Go Account OAuth / Enrollment Engine** (`/api/account/oauth/{start,poll,complete}`, root-only, short-TTL 10–15 min single-use `state`/`nonce`/PKCE `code_verifier`, OWASP ASVS compliant, encrypted-at-rest, zero plaintext token return/logging) so admins can authorize accounts directly inside `new-api` without running `sub2api` or external OAuth helpers:

1. **Claude & Codex Interactive Login (building on `12-10-account-pool-channel`)**
   - **Claude (`anthropic`)**: ① OAuth PKCE (generate URL -> paste callback code/URL), ② Setup-Token OAuth, ③ **SessionKey Cookie one-click exchange** (auto-discover org UUID -> exchange for OAuth / Setup-Token). Ref: `D:/My2KProjects/sub2api/backend/internal/service/oauth_service.go` & `handler/admin/account_handler.go:2408-2523`.
   - **Codex (`openai`)**: ① OAuth PKCE (generate URL -> paste callback code/URL), ② Codex PAT / Refresh Token import. Ref: `D:/My2KProjects/sub2api/backend/internal/handler/admin/openai_oauth_handler.go:114-367`.
2. **Gemini OAuth & Gemini CLI (Code Assist)**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/{gemini_oauth_service,geminicli_codeassist,gemini_quota,gemini_token_refresher}.go` & `handler/admin/gemini_oauth_handler.go:40-93`.
   - Native PKCE OAuth login + file import, encrypted token storage & auto-refresh, quota/usage visibility in Accounts page, and relay through `account_pool` channel.
3. **Antigravity OAuth**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/{antigravity_oauth_service,antigravity_quota_fetcher,antigravity_credits_overages,antigravity_privacy_service,antigravity_token_refresher}.go` & `handler/admin/antigravity_oauth_handler.go:23-77`.
   - Native PKCE OAuth login + import, quota & overage credits display, privacy/identity handling, and Claude/Gemini compatibility relay.
4. **Grok OAuth**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/{grok_oauth_service,grok_quota_fetcher,grok_media,grok_audio,grok_team_rate_limit,grok_token_refresher}.go` & `handler/admin/grok_oauth_handler.go:54-408`.
   - Native PKCE OAuth login, **SSO Token batch exchange to OAuth accounts (`CreateAccountsFromSSO`)**, optional password auth, quota & media eligibility display, media/audio/chat relay, team rate-limit awareness.
5. **Additional Coding Subscription Providers**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/{ollama_cloud_usage,opencode_go_usage,cline_usage,command_code_usage,cn_provider_quota_service}.go`.
   - Account storage, usage/quota fetching, and relay support for Ollama Cloud, OpenCode Go, Cline, Command Code, and supported domestic Coding plans.

## Phase 2 — Anti-Ban Hardening, Fingerprinting & Account Scheduling

1. **TLS Fingerprint Profiles (uTLS)**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/tls_fingerprint_profile_service.go` & `handler/admin/tls_fingerprint_profile_handler.go`.
   - Admin CRUD for TLS fingerprint profiles (Claude Code, Codex, Chrome, custom JA3/JA4 presets) + optional per-account binding on the Accounts page; pool outbound HTTP transport uses uTLS when bound, leaving standard channels untouched.
2. **Automatic Client Version Sync & Identity Alignment**
   - Reference: `claude_code_version_sync_service.go`, `openai_codex_version_sync_service.go`, `openai_codex_fingerprint.go`, `openai_codex_turn_metadata.go`.
   - Background sync (with safe fallback/override) of latest Claude Code / Codex client version headers, UA, `turn_metadata`, and OAuth system prompt framing.
3. **Account-Level Anti-Ban Scheduling, Quota Auto-Pause/Resume & Log Attribution**
   - **Per-account concurrency & active session cap** (`session_limit_cache.go`).
   - **Per-account user message serialization queue** (`user_msg_queue_service.go`) to avoid concurrent-turn bursts on a single OAuth account triggering upstream bans.
   - **5h / 7d window quota-aware scheduling** (`account_scheduling_threshold_eval.go`) — proactively shift traffic away from accounts approaching window exhaustion.
   - **Per-account low-quota auto-pause & refresh auto-resume** (ref `D:/My2KProjects/cnb2api-panel/src/quota-protection.mjs`): each account can configure a low-quota threshold matching its native `quota_buckets[]` unit (remaining `< X%` for rolling 5h/7d windows, or remaining `< N` credits/units for CNB/CodeBuddy/WorkBuddy/CodeArts/ZCode). Dropping below threshold enters a dedicated **`quota_paused` (`低额度暂停`)** state (strictly separate from manual `disabled`). When a window resets (`resets_at`) or quota refresh confirms balance recovered above threshold (with optional resume threshold to prevent flapping), auto-resume ONLY `quota_paused` accounts — **NEVER auto-enable a manually `disabled` account**.
   - **Temporary unschedulable cooldown (`temp_unsched.go`) & 403/500 circuit breakers** (`openai_403_counter.go`, `internal500_counter.go`).
   - **Scheduled account health probes (`scheduled_test_runner_service.go`)** — configurable periodic verification per account/pool with status reporting in the Accounts page.
   - **Admin-only bound account attribution in Usage Logs & Error Monitor**: whenever an `account_pool` channel handles a request, record non-secret `account_id` and `account_name` in admin-only log metadata (`isAdmin` gated — NEVER leaked to regular non-admin users, NEVER storing credentials). Display the hit account directly in the **Channel** column of Usage Logs (`使用日志`) and Error Monitor (`错误监控`) (desktop table + 375px mobile card + details dialog) with account filter support for instant fault troubleshooting.
   - **Per-Channel Account Priority & Weight Management (Dual Entry, One Shared Wide Dialog)**:
     - Backend: extend `ChannelSettings.account_pool` (backward compatible with `account_ids`) with optional per-channel overrides `bindings: [{ account_id, priority?, weight?, enabled? }]` (unset `priority`/`weight` inherits the account's own defaults; binding the same account to multiple channels allows independent priority/weight per channel). Expose a root-only channel account-pool update path so quick edits save directly without reloading the whole channel form.
     - Frontend (reuse one shared wide dialog component matching `web/src/features/channels/components/dialogs/multi-key-manage-dialog.tsx` conventions — NO duplicated table code):
       1. **Entry 1 (Fast Frequent Tuning)**: In the Channels table row actions / submenu (`data-table-row-actions.tsx`), right alongside **Manage Multi-Key**, add **Manage Account Pool** (`管理账号池`) to open the wide dialog directly in one click — edit per-account priority, weight, enabled switch, search/batch bind/unbind, batch set priority/weight, and see live status & `quota_buckets[]` bars.
       2. **Entry 2 (Inside Channel Edit Drawer)**: In `channel-mutate-drawer.tsx`, display a compact summary card ("Bound X accounts · Y active / Z paused") + **Configure Accounts & Weights** button that opens the exact same dialog (works for both creating and editing a channel).

## Hard Constraints

- **Redesigned Add-Account UI UX (DO NOT copy sub2api's add-account modal)**: sub2api's add-account UI is cluttered and confusing — do NOT port it 1:1. Build a clean, linear 3-step guided drawer/dialog in `new-api`'s React 19 + Base UI + Tailwind 4 style:
  1. **Step 1 — Platform**: clean categorized platform picker (Claude, Codex, Gemini, Antigravity, Grok, CNB Org, CodeArts, CodeBuddy, ZCode, Other).
  2. **Step 2 — Connection Method**: show ONLY the methods supported by the chosen platform (defaulting to the primary one: Online OAuth / Paste Token or Cookie / Batch File Import); OAuth auto-fills account label, email, and plan.
  3. **Step 3 — Essentials + Collapsible Advanced**: only Name, optional Proxy, and Notes visible by default; tuck concurrency, priority, rate multiplier, TLS fingerprint, and expiry/auto-pause into a collapsed **Advanced** disclosure so common additions take two clicks.
- **Unified multi-unit quota display**: share the typed `quota_buckets[]` presentation contract defined in `12-12-multi-2api-credentials-and-cnb-org` M5 across all platforms (Claude 5h/7d/Opus, Codex primary/secondary windows, Gemini/Antigravity/Grok model windows + overage credits, CNB/CodeBuddy/WorkBuddy/CodeArts credits, ZCode multi-bucket), preserving native units and reset times and distinguishing failed fetches from zero.
- **Zero regression on existing channels**: non-pool channels remain byte-for-byte unchanged.
- **Billing gate**: read `.agents/rules/billing.md` in full before editing any relay usage extraction or billing path.
- **OWASP ASVS compliance**: all OAuth tokens/cookies/keys encrypted at rest, root-only access, masked in UI, never logged; all SSRF checks enforced on custom probe/OAuth URLs.
- **3-Database compatibility**: SQLite, MySQL >= 5.7.8, PostgreSQL >= 9.6 verified fresh + upgrade + idempotent in GitHub Actions.
- **Frontend reuse**: React 19 + TanStack + Base UI + Tailwind 4, shared components first (`web/AGENTS.md`), all 7 locales, Playwright 1440 + 375 (light + dark).

## Acceptance Criteria

- [ ] Phase 0: CPA single/batch `.json` and `.zip` auth files (Claude, Codex, Gemini, Antigravity, Kimi, xAI, etc.) import cleanly into the Account Store alongside sub2api JSON; root can 1-click import selected CPA credentials server-side via `/v0/management/auth-files/download` with zero plaintext token exposure to browser/logs.
- [ ] Phase 1 platforms (Claude PKCE/Setup-Token/Cookie, Codex PKCE/PAT, Gemini OAuth/CLI, Antigravity, Grok PKCE/SSO-batch, Coding subscriptions) authorize natively via `/api/account/oauth/{start,poll,complete}`, refresh tokens, display quotas on the Accounts page, and relay cleanly via `account_pool` channels.
- [ ] Phase 2 TLS fingerprint profiles, client version sync, per-account session limits / message queue / window-aware scheduling / low-quota auto-pause & auto-resume (never overriding manual `disabled`) / temp-unsched / 403-500 breakers / scheduled probes work with full unit + 3-DB + Playwright coverage.
- [ ] Usage Logs & Error Monitor display the hit bound account (`account_name`) beside the channel in the Channel column for admins only (hidden from regular users, desktop + 375px) with zero credential leakage.
- [ ] Account-pool channels support per-channel account priority & weight overrides via ONE shared wide dialog accessible both from the Channels row action menu (matching Multi-Key Manage) and from the Channel Edit Drawer summary, with root-only API enforcement and Playwright coverage (desktop + 375px).
- [ ] Team 4 assigned slice: quota thresholds pause only low-quota accounts, stale/failed/missing samples never imply zero, refreshed/reset quota resumes only quota-paused accounts, and manual disabled/unschedulable accounts stay disabled; selection honors quota-window scheduling.
- [ ] Team 4 assigned slice: one shared account-binding dialog is reachable from both channel row actions and create/edit drawer, saves per-channel bindings/overrides server-side, and supports search, bind/unbind, enabled, priority, weight and status/quota display.
- [ ] Team 4 assigned slice: actual account IDs/names from attempted account-pool relay requests appear in admin Usage Logs and Error Monitor (desktop, mobile and details/filter surfaces), with no account metadata exposed to non-admins or exports.
- [ ] Team 4 assigned slice is wired through actual relay dispatch; a pure candidate list test alone is not acceptance.
- [ ] Zero regressions on existing channels, billing, and tests in GitHub Actions.
