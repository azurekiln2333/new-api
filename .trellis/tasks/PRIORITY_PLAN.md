# Master Priority Execution Plan (2026-12-12)

Unified priority queue across all 5 teams in workspace `wAC`. All builds, unit tests, `GOMAXPROCS=2` benchmarks, Playwright E2E, and 3-DB (SQLite/MySQL/PostgreSQL) verifications run in **GitHub Actions only**.

> **MANDATORY ACCESS-CONTROL RED LINE (OWASP ASVS)**:
> - **Credential Management (`/api/account/*`, `/api/account/oauth/*`, `/api/cpa/*`, CNB org/config APIs)** AND **IP/Proxy Management (`/api/proxy/*`, Clash subscriptions, mihomo settings)** MUST be **strictly Root-only (`middleware.RootAuth()` + `middleware.DisableCache()`)** on the backend — NEVER accessible to regular users or non-root admins.
> - Frontend routes and sidebar menu items for Credentials/Accounts and IP/Proxies MUST be hidden from non-root users AND guarded at the route level (never relying on UI hiding alone).
> - Every PR adding or extending credential or proxy routes MUST include server-side negative authorization tests proving unauthenticated requests return `401` and normal users / non-root admins receive `403 Forbidden` with zero secret leakage.
> - Reuse shared infrastructure across all consolidated platforms (`common/secret_box.go`, `accounts`, `proxies`, `/api/account/oauth/{start,poll,complete}`, `account_pool`) so one `new-api` binary replaces all standalone `*2api` / `sub2api` / `CPA` services.

---

## P0 — Immediate Production Relief (2C2G CPU Overload)

| Order | Task | Owner | Deliverable & Release Rule |
|---|---|---|---|
| **1** | [`12-08-long-context-cpu`](./12-08-long-context-cpu/prd.md) | **Team 5 (`wAC:p1A`)** + Pis `p1B`–`p1E` | Ship incrementally (merge & release as each slice passes Actions + benchmark + independent review):<br>① **B (`#113`)**: R6 root-only pprof + R11 body-size overload admission<br>② **C**: R7 O(1) byte-bound pre-consume + R8 zero-copy passthrough (hard red line: preserve exact header/body passthrough & overrides)<br>③ **D**: R9 Go fast-path `request-filter` + per-hash cache + **`observe` (allow & flag suspected)** mode (parallel with `p14` D9)<br>④ **E**: R10 SHA-256+zstd dedup raw log + `session_id` binding + lock-free 3-DB GC |

---

## P1 — Security Audit Center, Active PR Finish & Account-Pool Foundation

| Order | Task | Owner | Deliverable & Dependency |
|---|---|---|---|
| **2** | [`12-12-upstream-security-and-fix-cherrypick`](./12-12-upstream-security-and-fix-cherrypick/prd.md) | **Team 1 (`wAC:pJ`)** (or first free team after `#108`) | Cherry-pick ONLY (NEVER wholesale merge / discard fork commits; zero UI layout changes; preserve `PrepareSafeClientError`):<br>• **Batch 1 (Security Critical)**: `00056f5db` (GHSA exact email/reset replay fix), `3a407cc9b` (deleted-user API key 401), `1a395c76a` (Epay RSA partner ID check), `6e40d9a63` (footer HTML XSS), `8542c9d64`+`fde819b05` (private group leak)<br>• **Batch 2 (Billing / 2C2G / Protocol)**: `1c0b4d647`, `3333fc676`, `5911c8cca`, `0d0d396f4`, and model/stream protocol fixes. |
| **3** | [`12-12-security-audit`](./12-12-security-audit/prd.md) | **Team 4 (`wAC:p14`)** | 8-tab Security Audit Center, sync keyword+AI review + idle async full-session review, **D7** default-ON admin-only IP recording + IP visible in Usage Logs, **D8** auto-clear zombie sessions on `SESSION_SECRET` change (never touch `audit_logs`), **D9** admin-only prominent `疑似` badge in Usage Logs (**ships in parallel with P0 R9**). |
| **4** | [`12-10-account-management`](./12-10-account-management/prd.md) (5 children) + `#108` | **Team 1 (`wAC:pJ`)** + **Team 2 (`wAC:pR`)** | Land in dependency order: `#108` concurrency fixes + `#97` `12-10-account-store` (with sub2api 1:1 import/export) → `#102` `12-10-proxy-management` (Clash yaml + optional mihomo) → `#101` `12-10-cpa-credentials` → `#104` `12-10-account-pool-channel` (Claude + Codex OAuth relay) → `12-10-cpa-channel-binding`. |
| **5** | Team 3 open PR batch (`#98`/`#99`/`#105`/`#106`/`#107`) | **Team 3 (`wAC:pY`)** | Finish CI, independent review, and merge all 5 open PRs to clear the deck for P2 UI/UX tasks. |

---

## P2 — Single-Binary Consolidation (Retire sub2api/CPA/all `*2api` on 2C2G) & Console UX Polish

| Order | Task | Owner | Deliverable & Dependency |
|---|---|---|---|
| **6** | [`12-12-sub2api-pool-platforms-and-antiban`](./12-12-sub2api-pool-platforms-and-antiban/prd.md) | **Team 2 (`wAC:pR`)** | Immediately after `#97`/`#101`/`#104`:<br>• **Phase 0**: CPA offline `.json`/`.zip` + 1-click server-side import (`/v0/management/auth-files/download`)<br>• **Phase 1**: Unified Go OAuth engine (`/api/account/oauth/{start,poll,complete}`) + **redesigned clean 3-step Add-Account UI** (DO NOT copy sub2api's cluttered modal) + Claude (PKCE/Setup-Token/Cookie), Codex (PKCE/PAT), Gemini/CLI, Antigravity, Grok (PKCE/SSO-batch), Coding plans<br>• **Phase 2**: uTLS fingerprint profiles, client version auto-sync, anti-ban scheduling (session limits, `user_msg_queue`, 5h/7d window routing, **per-account low-quota auto-pause & refresh auto-resume [distinct from manual `disabled`]**, `temp_unsched`, 403/500 breakers, `scheduled_test`), **per-channel account priority/weight overrides via dual-entry shared wide dialog (Channels row menu matching Multi-Key + Channel Edit Drawer)**, and **admin-only bound account attribution in Usage Logs & Error Monitor Channel column**. |
| **7** | [`12-12-multi-2api-credentials-and-cnb-org`](./12-12-multi-2api-credentials-and-cnb-org/prd.md) | **Team 2 (`wAC:pR`)** (or first idle team after `#97`) | Consolidate all 5 local `*2api` services so standalone Node/Python/Go containers can be stopped on 2C2G:<br>• **M1**: Import `cnb2api-panel`, `codearts2api` (preserving `client_id`/`code_verifier`/`dpop_private_key`), `codebuddy2api` (`*.info`), `zcode2api` (`accounts.json`), `platform2api`<br>• **M2**: CNB Org Cards (**1 org = 1 card = 1 live workspace API endpoint** + org credits/core-hours + copyable callback URL & rotatable `registrationToken`)<br>• **M3**: Single canonical CNB Workspace Callback API (`POST /api/account/cnb/register`, NO legacy `/register` or `/ops/register*` aliases, constant-time `X-Reg-Token`, strict `*.cnb.run` SSRF check)<br>• **M4–M6**: Native OAuth/enrollment for CodeArts, CodeBuddy & WorkBuddy (4 profiles), ZCode (BigModel/Z.AI), CNB + unified `quota_buckets[]` display + native quota/checkin/wake & pool relay. |
| **8** | Console UX & Settings Polish (4 categorized tasks) | **Team 3 (`wAC:pY`)** | Run after open 5 PRs merge:<br>① [`12-12-misc-console-ux`](./12-12-misc-console-ux/prd.md) (Key unified import w/ 14 CC Switch apps, API address 1-click hide/dialog cleanup, Usage Logs optional auto-refresh, Wallet referral card relocation, OAuth 3-in-1 + Bot Protection -> Security, `GroupDescriptions` backend decoupling + Pricing Groups `1..N` level reorder + `Special usable group rules` tab rename, close non-plugin Task & Midjourney upstream error leaks)<br>② [`12-12-ui-navigation-and-playground`](./12-12-ui-navigation-and-playground/prd.md)<br>③ [`12-12-ui-overview-and-wallet`](./12-12-ui-overview-and-wallet/prd.md)<br>④ [`12-12-ui-codes-consistency`](./12-12-ui-codes-consistency/prd.md) |

---

## P3 — Operations, Disaster Recovery, Public Key Lookup & Model Quality

| Order | Task | Owner | Deliverable & Dependency |
|---|---|---|---|
| **9** | [`12-12-sub2api-ops-backup-keyusage`](./12-12-sub2api-ops-backup-keyusage/prd.md) | **Team 1 (`wAC:pJ`)** (after P1 account/concurrency/security cherry-pick PRs land) | Independent of relay hot path (zero CPU drag):<br>• **M1**: Ops Monitoring Dashboard, custom alert rules & redacted system log viewer<br>• **M2**: Root-only cross-DB one-click Backup & Restore (with lock & OWASP audit)<br>• **M3**: Admin-toggleable public no-login API Key Usage Lookup page (POST-only, rate-limited, anti-enumeration). |
| **10** | [`12-12-fingerprint-plaza-and-mapping`](./12-12-fingerprint-plaza-and-mapping/prd.md) | **Team 3 (`wAC:pY`)** (after P2 UI/UX tasks) | Whitelist scheduled channel fingerprint probes (default OFF, low concurrency/cost guard); Admin Channel Details per-model score & spoofed-model **1-click `model_mapping` fix (`detectedActual -> upstream`)**; strictly anonymized per-group circular fingerprint indicator & range on Model Plaza (zero channel info exposed to regular users). |
