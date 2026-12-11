# Sub2API Parity Part 1 — Additional Subscription Account-Pool Platforms & Anti-Ban Hardening

Category: **Account Pool Parity** (queued after `12-10-account-pool-channel` lands) | Priority: **P2** | Reference source: `D:/My2KProjects/sub2api` (port behavior to new-api GORM + React 19/Base UI/Tailwind 4; keep LGPL-3.0 notices on ported Go files; all builds, tests, Playwright & 3-DB checks run in GitHub Actions only).

## Goal

Close the remaining account-pool platform and anti-ban gaps between `sub2api` and `new-api` (beyond `12-10-account-pool-channel`, which covers Claude and Codex OAuth first) so the user can retire `sub2api` completely.

## Phase 1 — Additional Subscription Account-Pool Platforms

Extend the `account_pool` channel architecture (`12-10-account-store` + `12-10-account-pool-channel`) without altering any non-pool channel behavior:

1. **Gemini OAuth & Gemini CLI (Code Assist)**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/{gemini_oauth_service,geminicli_codeassist,gemini_quota,gemini_token_refresher}.go`.
   - OAuth login/import, encrypted token storage & auto-refresh, quota/usage visibility in Accounts page, and relay through `account_pool` channel.
2. **Antigravity OAuth**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/{antigravity_oauth_service,antigravity_quota_fetcher,antigravity_credits_overages,antigravity_privacy_service,antigravity_token_refresher}.go`.
   - OAuth login/import, quota & overage credits display, privacy/identity handling, and Claude/Gemini compatibility relay.
3. **Grok OAuth**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/{grok_oauth_service,grok_quota_fetcher,grok_media,grok_audio,grok_team_rate_limit,grok_token_refresher}.go`.
   - OAuth/session import, quota & media eligibility display, media/audio/chat relay, team rate-limit awareness.
4. **Additional Coding Subscription Providers**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/{ollama_cloud_usage,opencode_go_usage,cline_usage,command_code_usage,cn_provider_quota_service}.go`.
   - Account storage, usage/quota fetching, and relay support for Ollama Cloud, OpenCode Go, Cline, Command Code, and supported domestic Coding plans.

## Phase 2 — Anti-Ban Hardening, Fingerprinting & Account Scheduling

1. **TLS Fingerprint Profiles (uTLS)**
   - Reference: `D:/My2KProjects/sub2api/backend/internal/service/tls_fingerprint_profile_service.go` & `handler/admin/tls_fingerprint_profile_handler.go`.
   - Admin CRUD for TLS fingerprint profiles (Claude Code, Codex, Chrome, custom JA3/JA4 presets) + optional per-account binding on the Accounts page; pool outbound HTTP transport uses uTLS when bound, leaving standard channels untouched.
2. **Automatic Client Version Sync & Identity Alignment**
   - Reference: `claude_code_version_sync_service.go`, `openai_codex_version_sync_service.go`, `openai_codex_fingerprint.go`, `openai_codex_turn_metadata.go`.
   - Background sync (with safe fallback/override) of latest Claude Code / Codex client version headers, UA, `turn_metadata`, and OAuth system prompt framing.
3. **Account-Level Anti-Ban Scheduling & Health Controls**
   - **Per-account concurrency & active session cap** (`session_limit_cache.go`).
   - **Per-account user message serialization queue** (`user_msg_queue_service.go`) to avoid concurrent-turn bursts on a single OAuth account triggering upstream bans.
   - **5h / 7d window quota-aware scheduling** (`account_scheduling_threshold_eval.go`) — proactively shift traffic away from accounts approaching window exhaustion.
   - **Temporary unschedulable cooldown (`temp_unsched.go`) & 403/500 circuit breakers** (`openai_403_counter.go`, `internal500_counter.go`).
   - **Scheduled account health probes (`scheduled_test_runner_service.go`)** — configurable periodic verification per account/pool with status reporting in the Accounts page.

## Hard Constraints

- **Zero regression on existing channels**: non-pool channels remain byte-for-byte unchanged.
- **Billing gate**: read `.agents/rules/billing.md` in full before editing any relay usage extraction or billing path.
- **OWASP ASVS compliance**: all OAuth tokens/cookies/keys encrypted at rest, root-only access, masked in UI, never logged; all SSRF checks enforced on custom probe/OAuth URLs.
- **3-Database compatibility**: SQLite, MySQL >= 5.7.8, PostgreSQL >= 9.6 verified fresh + upgrade + idempotent in GitHub Actions.
- **Frontend reuse**: React 19 + TanStack + Base UI + Tailwind 4, shared components first (`web/AGENTS.md`), all 7 locales, Playwright 1440 + 375 (light + dark).

## Acceptance Criteria

- [ ] Phase 1 platforms (Gemini OAuth/CLI, Antigravity, Grok, Coding subscriptions) import, refresh tokens, display quotas on the Accounts page, and relay cleanly via `account_pool` channels.
- [ ] Phase 2 TLS fingerprint profiles, client version sync, per-account session limits / message queue / window-aware scheduling / temp-unsched / 403-500 breakers / scheduled probes work with full unit + 3-DB + Playwright coverage.
- [ ] Zero regressions on existing channels, billing, and tests in GitHub Actions.
