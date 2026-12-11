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

### M2. CNB Organization-Card View (`一个组织一个卡片`)
- Inside the Accounts/Credentials page, provide a dedicated **CNB Organizations** view/tab that groups CNB credentials by **`org` (organization slug)** — rendering **one card per organization** (reusing shared `Card`, `Progress`, `StatusBadge`, `CopyButton`, `ConfirmDialog` per `web/AGENTS.md` and `shadcn-ui` skill).
- Each organization card displays:
  - Organization slug/name, status summary, and aggregated CNB charge quota (`GET https://api.cnb.cool/{org}/-/charge/quota` & `volume`: `credit_in_milli / 1000` total/used/frozen credits + `*_in_sec / 3600` core-hours, with manual refresh & cached snapshot).
  - Nested workspace/repo rows belonging to that organization (`repo`, live `*.cnb.run` endpoint, `upstreamMode`, last registered/probed time, enabled switch).
  - Quick actions per org/workspace: refresh org quota, probe/wake workspace, copy or rotate `registrationToken` (write-only/masked after creation, with `ConfirmDialog` on rotate), edit/delete.

### M3. CNB Workspace Registration / Exchange API (`与工作区对换 API 接口`)
Reference: `D:/My2KProjects/cnb2api-panel/src/{app,registration-relay,store}.mjs`.
- Expose `cnb2api-panel`-compatible workspace address exchange/registration endpoints on `new-api` (note: `GET /register` remains untouched for the web SPA; backend user registration lives at `/api/user/register`, so zero route conflict):
  - `POST /ops/register` (matches CNB account by `X-Reg-Token`)
  - `POST /ops/register/:account_id` (explicit account ID + `X-Reg-Token`)
  - `POST /register` (legacy compatibility alias, admin-toggleable in settings)
- Behavior:
  - Authenticate `X-Reg-Token` using constant-time comparison (`subtle.ConstantTimeCompare`) against stored encrypted/hashed per-account `registrationToken`; apply IP + token brute-force rate limiting (OWASP ASVS).
  - Validate request body `{"uri": "..."}` strictly (max 4 KiB body, HTTPS `^[a-z0-9-]+-\d+\.cnb\.run$` allowlist with no userinfo/path/query/fragment, optional local-dev flag for tests, SSRF-safe).
  - Optional support for `x-cnb2api-registration-relay`, `x-cnb2api-relay-source`, `x-cnb2api-relay-revision` headers for idempotent multi-instance sync.
  - Atomically swap/update the account's live `endpoint` & `registered_at`, propagate the updated endpoint immediately to any bound `account_pool` / CNB channel routing cache, trigger an async non-blocking probe, and return the exchange acknowledgement JSON (`account_id`, `org`, `endpoint`, `registered_at`, `revision`).
  - Rotating an account's `registrationToken` immediately invalidates the old token.
  - Audit every workspace exchange and token rotation in `audit_logs` (recording `account_id`, `org`, and sanitized endpoint host — NEVER logging `X-Reg-Token`, `apiKey`, or `cnbToken`).

### M4. Follow-Up Native Quota Sync & Pool Relay Integration
- Connect imported `cnb`, `codearts`, `codebuddy`, and `zcode` credentials to their native quota/refresh/checkin/wake adapters and `account_pool` channel routing (reading `.agents/rules/billing.md` before any relay billing/usage changes), enabling full retirement of the standalone `*2api` panels.

## Hard Constraints

- **3-Database compatibility**: SQLite, MySQL >= 5.7.8, PostgreSQL >= 9.6 verified fresh + upgrade + idempotent in GitHub Actions.
- **OWASP ASVS security**: encrypted secrets at rest, root-only admin APIs, constant-time `X-Reg-Token` auth with rate limiting, strict SSRF & upload validation, sanitized audit logs.
- **Zero regression**: existing channels, auth routes (`/api/user/register`, SPA `/register`), and non-CNB account flows remain unchanged.
- **Frontend**: React 19 + TanStack + Base UI + Tailwind 4, all 7 locales, Playwright 1440 + 375 (light + dark) in GitHub Actions.

## Acceptance Criteria

- [ ] M1: Synthetic credential fixtures from `cnb2api-panel`, `codearts2api` (`codearts-*.json`), `codebuddy2api` (`*.info`), `zcode2api` (`accounts.json`), and `platform2api` import cleanly with partial-success reporting, encrypted storage, and masked display.
- [ ] M2: CNB Credentials view renders **one card per organization** with aggregated org credits/core-hours quota and nested workspace rows + quick actions (desktop + 375px, light + dark).
- [ ] M3: `POST /ops/register`, `POST /ops/register/:account_id`, and `POST /register` authenticate `X-Reg-Token` in constant time, reject invalid/SSRF URIs, atomically exchange the workspace `endpoint`, invalidate old tokens on rotation, and never leak tokens in logs/responses.
- [ ] M4: Native quota/probe/wake and `account_pool` relay hooks work cleanly with zero regressions in GitHub Actions.
