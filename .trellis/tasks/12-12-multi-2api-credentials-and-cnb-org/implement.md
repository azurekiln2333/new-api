# Implementation Plan — Multi-*2api Credentials and CNB Organizations

## Scope gate

Implement the full original task PRD M1–M6 in `E:\MyNewProjects\Temp\new-api-feat-multi-2api-cnb-20261217`; do not modify the main checkout or push. Preserve unrelated existing changes. Final handoff: `E:\MyNewProjects\Temp\new-api-key-routing-notes-20261206\handoff-20261217-multi-2api-cnb.md`.

After this Pi round's in-scope implementation and local targeted checks are complete, the handoff ends with `STATUS: DONE` to trigger user independent review. The handoff is not release acceptance. Report local commands/results separately from all pending hosted CI, three-real-database fresh/upgrade/idempotency, Playwright, independent review, merge, release and deployment checks. Keep the task non-DONE only if this implementation round or its assigned local focused tests remain incomplete/blocked.

## Ordered execution checklist

### 0. Preserve and establish baseline
- [ ] Confirm worktree/branch/HEAD and retain every pre-existing changed/untracked file.
- [ ] Read original M1–M6 PRD, Team 3 lead guidance, `pi-rules.md`, rotation brief, account/auth/security/backend/frontend specs and relevant complete source/test files before changing each layer.
- [ ] Record implementation baseline and route/source inventory. Add/extend regression tests before production changes wherever the observed gap is testable.

### 1. M1 — Five source import/export paths
- [ ] Keep existing CNB/CodeArts/CodeBuddy/ZCode behavior and regression fixtures; implement `platform2api-snapshot` file import/export shape from the referenced public adapter contract, preserving `system`/custom tags and typed quota snapshots.
- [ ] If server-side panel pull is implemented, require explicit configured HTTPS URL + management bearer secret, enforce DNS/IP rebinding-safe public egress, redirect policy, response byte/time bounds and never accept request-owned URLs; otherwise report this specific PRD item as not delivered rather than claim M1 complete.
- [ ] Test single/batch import, partial success, exact numeric values, invalid member isolation, secret encryption/masking, round-trip/export and transport/archive/path/symlink limits.

### 2. M2 — CNB organization management and cards
- [ ] Add a canonical organization projection from one CNB Account per org; represent endpoint health/cooldown, registration/probe times, enabled/upstream mode, quota freshness/error vs zero, and copy/rotation data without exposing stored verifier/secrets.
- [ ] Add RootAuth + DisableCache management endpoints for org list/details/actions, quota refresh, bounded safe probe/wake, enabled state, edit/delete and registration-token rotate; bind sensitive mutations to single-use Root browser proof and expected generation.
- [ ] Build the CNB Organizations tab/cards in the account feature using existing Card, Progress, StatusBadge, CopyButton and ConfirmDialog business components; include copyable callback URL and workspace environment snippet, quotas with credits and core-hours kept separate, desktop/mobile and loading/error/empty/cooldown states.
- [ ] Extend account API/type/query behavior and existing focused RTL tests. Preserve all seven locales, i18n sync and locale completeness.

### 3. M3 — One canonical callback
- [ ] Test route inventory proves the only callback is `POST /api/account/cnb/register`; no aliases and no collision with SPA `/register` or `/api/user/register`.
- [ ] Implement independent machine auth only through `X-Reg-Token`; keyed verifier storage/lookup with constant-time compare, IP and token rate limits, strict body-size/JSON parsing, no-store/security headers, uniform safe failure response and no secret logging.
- [ ] Validate exact HTTPS CNB workspace hostname, reject userinfo/port/path/query/fragment/IP literals and alternate encodings; safe probe must validate resolved and dialed addresses and redirects.
- [ ] Atomically publish endpoint/registration timestamp/revision to the row and bound account-pool/channel routing only after transaction commit; enqueue a bounded non-blocking probe and durable sanitized audit.
- [ ] Token creation/rotation returns raw token only once, persists verifier, consumes a root single-use proof bound to expected generation, immediately invalidates old verifier, rejects stale/replayed/expired proof, and redacts secrets in logs/audits/responses.
- [ ] Callback success is the exact raw top-level contract `{ok:true, account_id, org, endpoint, registered_at, revision}` with unix timestamp and decimal-string revision; do not wrap in dashboard envelope.
- [ ] Extend backend route/controller/service tests for malformed/oversize bodies, missing/wrong/replayed tokens, rate limits, malformed/SSRF URIs, concurrent/stale rotation/update, commit/audit failure, no-network probe and secret leak scans.

### 4. M4 — Native OAuth enrollment
- [ ] Extend the existing account enrollment engine rather than introduce a parallel flow. Map each supported provider/profile to explicit start/poll/complete behavior and safe provider endpoints.
- [ ] CodeArts: 15-minute single-use ticket/PKCE/ES256 DPoP state, browser URL, snap-manager poll and pasted-code completion; store verifier/client/private key only in encrypted credentials.
- [ ] CodeBuddy/WorkBuddy: four profiles (cn-cli, cn-work, intl-cli, intl-work), device OAuth poll and direct refresh-token exchange.
- [ ] ZCode: BigModel cn + Z.AI intl browser flow, callback URL redeem, JWT/OAuth token paste and isolated per-account fingerprint.
- [ ] CNB guided enrollment creates account, one-time registration secret, environment snippet, polls canonical callback and probes workspace.
- [ ] Add deterministic provider protocol tests for success, bad issuer, expiration, replay, state/session mismatch, cancellation, unsafe redirects, secret leakage and auth bypass. Preserve current single-use state/PKCE lifecycle.

### 5. M5 — Typed polymorphic quota contract
- [ ] Define a typed `quota_buckets[]` wire model with kind/unit, total/used/remaining/frozen or utilization/window/reset/expiry and explicit unavailable/error/known-zero state.
- [ ] Normalize Claude, Codex, Gemini/Antigravity/Grok, CNB org, four CodeBuddy profiles, CodeArts and ZCode native bucket families without mixing units or collapsing unknown to zero.
- [ ] Reuse one projection in AccountUsageCell, account details and CNB cards; use `@/lib/format`, `@/lib/currency` and `toIntlLocale` for display.
- [ ] Add model/service and frontend behavior tests for each bucket family, independent units, reset metadata, failed fetch vs zero, all locale formatting and mobile presentation.

### 6. M6 — Refresh/check-in/probe/wake/pool integration
- [ ] Wire the imported/OAuth account credentials to native bounded Go quota/refresh/check-in adapters and existing account-pool channel routing.
- [ ] Reuse common account lifecycle/scheduler mechanisms, bounded per-provider HTTP clients, cancellation and safe logging; do not add hot-path DB row locks, persistent drain markers or unbounded loops.
- [ ] Do not alter billing multipliers, usage derivation, preconsume/settlement or consume logs. If the implementation touches any billing gate, read `.agents/rules/billing.md` in full before proceeding and add accounting-specific regression coverage.
- [ ] Add contract tests for refresh success/failure/expiry, check-in idempotency, wake/probe cancellation, pool route refresh and zero regression of other platforms.

### 7. End-to-end and seven locales
- [ ] Add/extend a single focused backend test file per cohesive feature area, consolidating assertions in existing suitable files where possible.
- [ ] Add/extend account feature RTL tests for import source, org card, actions, secret masking, quota states and responsive-accessibility behavior.
- [ ] Add Playwright at 1440px and 375px, light and dark, using real embedded Go binary + empty SQLite, `/api/setup`, `loginAsRoot`, and API helper; no direct DB fixtures, fixed sleeps or secret exposure.
- [ ] Ensure new UI keys exist with reviewed translations in en, zh, zh-TW, fr, ru, ja, vi; run approved i18n sync/check without modifying `web/scripts/add-missing-keys.mjs`.

### 8. Verification, review handoff and cleanup
- [ ] Add/extend the focused regression test source alongside each implementation; do not run local `verify.ps1`, Go tests/vet, Vitest, Rsbuild, full builds or Playwright in this round, per the user's 2026-12-17 acceleration directive.
- [ ] The only final local validation commands are `git status --short` and `git diff --check`. Do not claim tests passed merely because test code was added. Record that test execution is pending.
- [ ] Inspect the complete source diff. Do not remove or overwrite pre-existing files; no generated build/log artifacts, no Bun install, no push.
- [ ] Complete the implementation handoff with final line `STATUS: DONE` once in-scope implementation and test source are written and the two allowed Git checks are clean. Explicitly identify all pending focused local test execution, hosted CI, real three-DB fresh/upgrade/idempotency, Playwright, independent review, merge/release/deployment checks. This status is an implementation handoff trigger only, never test, release, or deployment acceptance.
