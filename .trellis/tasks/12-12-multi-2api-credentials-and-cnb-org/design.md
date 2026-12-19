# Design: Multi-*2api Accounts and CNB Organizations

## Scope and boundaries

This is a continuation of the existing `12-12-multi-2api-credentials-and-cnb-org` task in the assigned feature worktree, based on `8c72298c483f2b5d379a11023d5363f5a250f11f`. Preserve unrelated worktree contents and the merged account-management contracts. Do not modify the main checkout or push. The deliverable remains the full original M1–M6 PRD: credential import/export, CNB organization management and one callback route, native OAuth enrollment, polymorphic quota presentation, and account-pool refresh/check-in/probe/wake integration. Do not silently narrow M4–M6.

## Data flow and ownership

- Import HTTP controller owns authenticated Root session, bounded multipart request parsing, cache policy and durable secret-free authorization audit. `service/account_credential_files.go` owns source format validation, archive expansion, normalization, partial per-item results and safe provider document round-trips. `model.Account` owns row-bound encryption and transactional writes.
- CNB organizations remain one `model.Account` row each (`platform=cnb`), using encrypted credentials and the existing masked management projection. Organization identity is derived from validated credential data, never an account identifier supplied by the callback. The public workspace URL is kept separate from the registration credential.
- Exactly one unauthenticated machine callback is registered: `POST /api/account/cnb/register`. It is not in the RootAuth management group, gets explicit no-store/security headers and tight body limits, and is authorized only by `X-Reg-Token`. Lookup uses a keyed token fingerprint and constant-time verification; rate limiting is applied before and after token identity is known. Callback input is decoded strictly and the endpoint is validated before persistence or outbound network access. Endpoint update and registration metadata are written transactionally; audit is durable and contains only account/org identifiers and a validated host. Probe is asynchronous, bounded, and uses the project's safe outbound client/DNS/IP checks.
- Management APIs stay in `/api/account/*`, RootAuth + DisableCache; token rotation invalidates the previous fingerprint atomically with the encrypted credential update. Responses never expose usable credentials; the workspace snippet is a one-time display/copy action.
- React account UI consumes typed account/quota wire contracts from `features/accounts`; it composes existing dialog, Card, CopyButton, ConfirmDialog, Progress and StatusBadge components. All user-facing strings use existing i18n conventions and all seven locales. Playwright exercises the real embedded frontend/API with setup/login helpers at 1440px and 375px in light/dark themes.
- OAuth uses the existing account enrollment engine and its flow/session ownership, expiry and single-use state. Provider adapters own protocol-specific authorize/poll/complete/refresh behavior; persisted credentials stay encrypted. Quota adapters normalize provider facts into typed `quota_buckets[]` with units and explicit unavailable/error vs known zero. Existing account-pool scheduling/refresh/check-in functions remain the shared runtime boundary; billing quantities and settlement are out of scope unless an actual billing path is changed, in which case `.agents/rules/billing.md` is a mandatory pre-read.

## Security and compatibility constraints

- Retain root browser-session access for management, current security proofs and durable audit ordering. The callback does not inherit browser-session auth and cannot be satisfied with a PAT or account ID.
- Treat the callback token as a bearer credential: constant-time compare, no token in logs/audit/errors, low-rate abuse controls, strict body and host validation, no cache, no redirects or unbounded egress, and immediate old-token revocation on rotation. Compare every candidate fingerprint without early-exit behavior where the candidate set is scanned.
- Do not allow arbitrary URLs in provider metadata or `platform2api` pulls. Server-side pull is opt-in only, uses a configured HTTPS endpoint and management credential, rejects private/link-local/loopback/reserved destinations after DNS resolution and on every redirect/connection, and has byte/time limits.
- Preserve current import exact-number and source-document fidelity, partial success, encryption, secret masking and ZIP path/symlink/size protections. Never directly use `encoding/json` marshal/unmarshal in root business code.
- Any persisted schema/index/migration change must be compatible with SQLite, MySQL >= 5.7.8 and PostgreSQL >= 9.6, with actual three-engine fresh/upgrade/idempotency verification. No billing code change is implied by the quota display contract.
- Preserve P0 #174–#177, the root-only account-store and proxy/credential policy, the independent main/log database distinction, and the protected project/author identity.

## Implementation sequence

1. Establish failing focused tests for importer gaps and the callback contract; verify existing M1 behavior and route ownership before extending it.
2. Complete all five import formats, including `platform2api` snapshot and any opt-in safe pull, retaining current importer semantics.
3. Add CNB organization API/model projection, token rotation, quota/probe actions and responsive organization-card UI.
4. Implement the unique callback route, keyed token lookup, rate-limit layers, strict endpoint validation, transaction/audit, and async safe probe; add failure, replay, rotation and leak regressions.
5. Add OAuth enrollment adapters for CodeArts, all four CodeBuddy/WorkBuddy profiles, both ZCode realms, and CNB callback wizard, reusing the shared state lifecycle.
6. Normalize native quotas into typed buckets and connect refresh/check-in/wake to existing account-pool paths without changing billing settlement.
7. Complete all seven locales, focused frontend tests and real-service Playwright coverage; run only targeted `verify.ps1` checks permitted by the brief. Record blocked external/three-DB checks explicitly.

## Rollback

Keep changes additive where possible. If a migration or callback security invariant fails, disable the new routes/feature and revert the specific schema/API/UI additions as one unit; do not weaken validation or remove existing account rows/credentials. After this Pi round's implementation and assigned local targeted checks pass, the handoff ends with `STATUS: DONE` and triggers the user's independent review. The handoff must explicitly distinguish local evidence from pending hosted CI, real three-database upgrade/idempotency, E2E, release and deployment checks. This status is not a claim that those checks passed or that the feature is accepted for release.
