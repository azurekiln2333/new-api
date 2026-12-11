# Multi-*2api Credential Management Import, CNB Organization Cards & Workspace Exchange API

Category: **Account & Credential Management Extension** (queued P2 after `12-10-account-store` #97 & `12-10-account-pool-channel`) | Priority: **P2** | All builds, tests, Playwright & 3-DB checks run in GitHub Actions only.

## Goal

Extend `new-api`'s Account/Credential management page (`12-10-account-store`) so it natively imports and manages credentials from all five local `*2api` projects under `D:/My2KProjects/` — **`cnb2api-panel`**, **`codearts2api`**, **`codebuddy2api`** (`codebuddy2api-main/codebuddy2api`), **`zcode2api`** (`zcode2api/ZCode2api`), and **`platform2api`** — with an **organization-card view for CNB** (`一个组织一个卡片`) and a **CNB workspace registration/exchange API** (`与工作区对换 API 接口`).

## Requirements

### M1. Multi-Source Credential Importers (unified into the Account Import dialog)
All importers validate per item (partial-success report so one bad entry never aborts a batch), encrypt credentials at rest (requiring fixed `CRYPTO_SECRET` / `SESSION_SECRET`), remain root-only, mask secrets in UI/API responses, never log raw tokens/keys, and enforce strict file-size / ZIP-bomb / path-traversal / symlink checks:

1. **`cnb2api-panel` (`D:/My2KProjects/cnb2api-panel/src/{store,app,quota}.mjs`)**
   - Import CNB account/org JSON records (`id`, `name`, `org`, `repo`, `endpoint`, `apiKey`, `cnbToken`, `registrationToken`, `upstreamMode` [`inherit`/`auto`/`ide`/`classic`], `group`, `enabled`).
2. **`codearts2api` (`D:/My2KProjects/codearts2api/internal/auth/auth.go`)**
   - Import single/batch `codearts-*.json` or `.zip` archive (`user_id`, `user_name`, `domain_id`, `cloud_dragon_token`, `access_key_id`, `secret_access_key`, `expiration`, `refresh_token`, `code_verifier`, `client_id`, `dpop_private_key` ES256 JWK). Preserve `client_id`, `code_verifier`, and `dpop_private_key` verbatim so STS token refresh never fails with `InvalidDPoPHeader` / `invalid client id`.
3. **`codebuddy2api` (`D:/My2KProjects/codebuddy2api-main/codebuddy2api/app/credential_io.py`)**
   - Import single/batch `*.info` credential files or `.zip` archive (rejecting symlinks, non-regular files, path separators, >1 MiB per file), mapping tokens and credits/cooldown metadata cleanly into `accounts`.
4. **`zcode2api` (`D:/My2KProjects/zcode2api/ZCode2api/zcgw-coding.mjs`)**
   - Import `accounts.json` batch payload or single token payload (`jwt`, `oauthProvider`, `bigmodelAccessToken` / `zaiAccessToken`, `codingPlanProvider`, `realm`, manual `weight`, per-account device fingerprint seed), preserving normalized GLM-5.3 / Flash quota metadata.
5. **`platform2api` (`D:/My2KProjects/platform2api/src/{accounts,adapters/README}.md`)**
   - Import unified `platform2api` channel/account snapshots (and optional server-side pull via configured panel URL + management bearer key with SSRF protection), preserving `system` tags (`cnb`, `codebuddy`, `zcode`), user custom tags, and normalized `quota{total, used, remaining, unit}` display.

### M2. CNB Organization-Card View (`1 个组织 = 1 张卡片 = 1 个工作区 API 地址`)
- Inside the Accounts/Credentials page, provide a dedicated **CNB Organizations** view/tab where **each CNB organization is rendered as one self-contained card** (1 organization = 1 card = 1 live workspace API endpoint `https://*-<port>.cnb.run`, reusing shared `Card`, `Progress`, `StatusBadge`, `CopyButton`, `ConfirmDialog` per `web/AGENTS.md` and `shadcn-ui` skill).
- Each CNB organization card displays:
  - Organization slug/name, bound repo, online/cooldown status badge, and its **live workspace API endpoint (`endpoint`)** + upstream mode (`inherit`/`auto`/`ide`/`classic`) + last registered/probed timestamp.
  - Aggregated CNB charge quota (`GET https://api.cnb.cool/{org}/-/charge/quota` & `volume`: `credit_in_milli / 1000` total/used/frozen credits + `*_in_sec / 3600` core-hours, with manual refresh & cached snapshot).
  - Direct **Workspace Integration section** (compact copyable **Callback API URL** `https://<domain>/ops/register/<org_id>`, masked `registrationToken` with one-click copy/rotate + `ConfirmDialog`, and a ready-to-copy env snippet for the CNB workspace).
  - Quick actions: refresh org quota, probe/wake workspace, enabled toggle, edit, delete.

### M3. CNB Workspace Callback / Registration API (`与 CNB 工作区对接交换 API 地址`)
Reference: `D:/My2KProjects/cnb2api-panel/src/{app,registration-relay,store}.mjs`.
- Because each CNB organization has its own dynamic workspace API address (`*.cnb.run`) that changes when the workspace restarts, expose `cnb2api-panel`-compatible workspace callback/exchange endpoints on `new-api` (note: `GET /register` remains untouched for the web SPA; backend user registration lives at `/api/user/register`, so zero route conflict):
  - `POST /ops/register` (identifies the target CNB organization by constant-time matching `X-Reg-Token`)
  - `POST /ops/register/:org_id` (explicit CNB organization ID + `X-Reg-Token`)
  - `POST /register` (legacy compatibility alias, admin-toggleable in settings)
- Behavior:
  - Authenticate `X-Reg-Token` using constant-time comparison (`subtle.ConstantTimeCompare`) against the organization's stored encrypted/hashed `registrationToken`; enforce IP + token brute-force rate limiting (OWASP ASVS).
  - Validate request body `{"uri": "..."}` strictly (max 4 KiB body, HTTPS `^[a-z0-9-]+-\d+\.cnb\.run$` allowlist with no userinfo/path/query/fragment, optional local-dev flag for tests, SSRF-safe).
  - Optional support for `x-cnb2api-registration-relay`, `x-cnb2api-relay-source`, `x-cnb2api-relay-revision` headers for idempotent multi-instance sync.
  - Atomically swap/update that **organization's live API `endpoint`** & `registered_at`, propagate the updated endpoint immediately to any bound CNB channel / `account_pool` routing cache, trigger an async non-blocking probe, and return the exchange acknowledgement JSON (`account_id`, `org`, `endpoint`, `registered_at`, `revision`).
  - Rotating an organization's `registrationToken` immediately invalidates the old token.
  - Audit every workspace exchange and token rotation in `audit_logs` (recording `account_id`, `org`, and sanitized endpoint host — NEVER logging `X-Reg-Token`, `apiKey`, or `cnbToken`).

### M4. Native OAuth / Interactive Login Flows for All `*2api` Providers (Single-Binary Consolidation for 2C2G)
Plug all 4 `*2api` interactive authorization flows directly into `new-api`'s unified Go enrollment engine (`/api/account/oauth/{start,poll,complete}` shared with `12-12-sub2api-pool-platforms-and-antiban`), eliminating the need to keep separate Node/Python/Go `*2api` services running on the 2C2G server:

1. **CodeArts (`codearts2api` — `D:/My2KProjects/codearts2api/internal/server/oauth.go` & `internal/upstream/dpop.go`)**
   - **Mode**: Ticket + PKCE + ES256 DPoP keypair generated server-side (15-min single-use TTL); return browser authorize URL; backend polls `snap-manager` AND supports manual paste-authorization-code fallback (`complete`); persist `client_id`, `code_verifier`, and `dpop_private_key` encrypted with the issued STS credentials.
2. **CodeBuddy (`codebuddy2api` — `D:/My2KProjects/codebuddy2api-main/codebuddy2api/app/auth_oauth.py` & `platform2api/src/adapters/codebuddy.mjs:265-297`)**
   - **Mode**: Supports both **CN (`cn`)** and **International (`intl`)** sites: ① Browser/Device OAuth (`start` returns `verification_uri` + `flowId` -> `poll` exchanges and saves credentials), ② direct **Refresh Token exchange** (`X-Refresh-Token` -> full access/refresh token payload).
3. **ZCode (`zcode2api` — `D:/My2KProjects/zcode2api/ZCode2api/{zcgw-oidc,zcgw-coding,zcgw-fingerprint}.mjs` & `platform2api/src/adapters/zcode.mjs:238-324`)**
   - **Mode**: Supports both **BigModel (`cn`)** and **Z.AI (`intl`)**: ① Browser OAuth (`start` returns `authorizeUrl` + `flowId` -> auto `poll` + manual paste-callback-URL `complete`/redeem fallback), ② direct **JWT / OAuth access token paste** with automatic upstream customer profile & plan discovery and per-account isolated device fingerprint derivation.
4. **CNB (`cnb2api` — `D:/My2KProjects/cnb2api-panel/src/app.mjs:401-431` & `platform2api/src/adapters/cnb.mjs:263-375`)**
   - **Mode**: Guided workspace enrollment wizard: collect org/repo/proxyKey/cnbToken -> create CNB account & issue one-time `registrationToken` -> display workspace env snippet & poll until the CNB workspace calls back `POST /ops/register` (M3) -> run probe to confirm healthy.

### M5. Native Quota Sync, Check-in & Pool Relay Integration
- Connect imported and OAuth-enrolled `cnb`, `codearts`, `codebuddy`, and `zcode` credentials to their native Go quota/refresh/checkin/wake adapters and `account_pool` channel routing (reading `.agents/rules/billing.md` before any relay billing/usage changes), allowing all standalone `*2api` containers (`cnb2api-panel`, `codearts2api`, `codebuddy2api`, `zcode2api`, `platform2api`) to be shut down cleanly to free 2C2G RAM & CPU.

## Hard Constraints

- **Redesigned Add-Account UI UX (DO NOT copy sub2api's add-account modal)**: All `*2api` and CNB org additions plug into the clean 3-step guided drawer/dialog (Step 1 Platform -> Step 2 Platform-specific connection method -> Step 3 Essentials + collapsed Advanced), built strictly with `new-api`'s React 19 + Base UI + Tailwind 4 shared components.
- **3-Database compatibility**: SQLite, MySQL >= 5.7.8, PostgreSQL >= 9.6 verified fresh + upgrade + idempotent in GitHub Actions.
- **OWASP ASVS security**: encrypted secrets at rest, root-only admin APIs, constant-time `X-Reg-Token` auth with rate limiting, strict SSRF & upload validation, sanitized audit logs.
- **Zero regression**: existing channels, auth routes (`/api/user/register`, SPA `/register`), and non-CNB account flows remain unchanged.
- **Frontend**: React 19 + TanStack + Base UI + Tailwind 4, all 7 locales, Playwright 1440 + 375 (light + dark) in GitHub Actions.

## Acceptance Criteria

- [ ] M1: Synthetic credential fixtures from `cnb2api-panel`, `codearts2api` (`codearts-*.json`), `codebuddy2api` (`*.info`), `zcode2api` (`accounts.json`), and `platform2api` import cleanly with partial-success reporting, encrypted storage, and masked display.
- [ ] M2: CNB Credentials view renders **one card per organization (1 org = 1 card = 1 live workspace API endpoint)** with org credits/core-hours quota, copyable callback URL + rotatable `registrationToken`, and quick probe/wake actions (desktop + 375px, light + dark).
- [ ] M3: `POST /ops/register`, `POST /ops/register/:org_id`, and `POST /register` authenticate `X-Reg-Token` in constant time, reject invalid/SSRF URIs, atomically update that org's live workspace API `endpoint`, invalidate old tokens on rotation, and never leak tokens in logs/responses.
- [ ] M4: Native OAuth/interactive enrollment works in-app for CodeArts (Ticket+PKCE+DPoP poll/code), CodeBuddy (CN/INTL OAuth poll + Refresh Token), ZCode (BigModel/ZAI OAuth poll/redeem + Token paste), and CNB (registration-token wizard + live callback poll), with OWASP ASVS single-use short-TTL state/verifier enforcement and zero secret leaks.
- [ ] M5: Native quota/refresh/checkin/probe/wake and `account_pool` relay hooks work cleanly in Go with zero regressions in GitHub Actions so standalone `*2api` services can be retired on 2C2G.
