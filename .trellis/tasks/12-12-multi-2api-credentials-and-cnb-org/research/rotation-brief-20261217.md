# Team 3 / wAC:p3H rotation brief — 2026-12-17

Owner: `12-12-multi-2api-credentials-and-cnb-org`; assigned worktree only: `E:\MyNewProjects\Temp\new-api-feat-multi-2api-cnb-20261217`. Lead source: `E:\MyNewProjects\Temp\new-api-key-routing-notes-20261206\team3-lead-guidance.md`; standing rules: `pi-rules.md`. Preserve all pre-existing work. Never edit the main checkout, push, run broad/full local test commands, or bypass `E:\MyNewProjects\Temp\local-ci-tools\verify.ps1` for local verification.

## User acceptance and scope

- Multi `*2api` credential import; one CNB organization per card; exactly one `POST /api/account/cnb/register`; RootAuth for management; callback uses independent strict `X-Reg-Token` authentication, rate limiting, no-store and safe outbound behavior; callback acknowledgement has top-level `ok: true`.
- Complete original task PRD M1–M6, not only the callback: all five import sources, CNB cards/actions, canonical callback, native OAuth enrollment, typed mixed-unit quotas, refresh/check-in/wake/account-pool integration. Add focused backend/frontend regressions, all seven locales, and real embedded-app Playwright E2E.
- M1 sources: cnb2api-panel, CodeArts, CodeBuddy + WorkBuddy four profiles, ZCode, platform2api snapshot and only opt-in safe server pull. Preserve item-level partial success, encrypted secrets, exact numeric/source data, masking, archive and file limits, no secret logging.

## Frozen design / security contracts

- Account management stays under `/api/account/*` with RootAuth and DisableCache. Keep existing account-store/browser-session/proof contracts.
- The sole callback is `POST /api/account/cnb/register`; no `/register` or `/ops/register*` aliases. No account ID or body organization chooses the target: only `X-Reg-Token` matching identifies one organization. Enforce constant-time verifier comparison, IP + token abuse limits, strict bounded JSON (`uri`, <=4 KiB), exact HTTPS CNB host allowlist, no credentials/path/query/fragment, safe DNS/IP-aware outbound probing, and no-cache headers.
- Callback response is a raw top-level acknowledgement `{"ok":true,"account_id":...,"org":"...","endpoint":"...","registered_at":<unix-seconds>,"revision":"<decimal>"}`. Do not wrap it in the dashboard `success/data` envelope. The exact decimal-string `revision`, sanitized host, registration timestamp and stable org/account identifiers are part of the source handoff contract.
- Registration secrets are never returned from ordinary list/detail/export APIs. Rotation generates a new high-entropy token, returns it only in the successful one-time rotation response, stores only a keyed verifier, and immediately invalidates the old verifier. Rotation requires Root session plus a single-use proof bound to the account and expected generation; stale generations reject. For imported legacy raw registration credentials, do not expose them in UI/API; make the supported rotation path explicit.
- Audit callback/rotation with account ID, org, sanitized endpoint host and outcome; never store raw `X-Reg-Token`, `apiKey`, `cnbToken`, proof, OAuth secret or usable auth token. Security proof and audit persistence failures fail closed.
- Update endpoint + registration metadata atomically and publish to bound channel/account-pool routes only after commit; async probe is bounded and non-blocking. Probe redirects and DNS re-resolution must not escape the fixed CNB public-host policy.
- CNB quota distinguishes unknown/error from zero and keeps credits distinct from core-hours. All quotas use typed `quota_buckets[]`, units, explicit availability and existing formatters/`toIntlLocale`.

## Cross-worktree safety inherited from lead

- Protect historical audit-chain actor signatures; never rewrite old actor_role or pending audit rows. Keep P0 #174–#177 invariants: no hot-path SQL locks on shared config rows; bounded Redis ZSET leases, 10-second batch heartbeat and graceful release; admin exemption from rate-limit and RelayApiGate; start system monitoring independently; keep SSE Flusher; refresh atomic snapshots across every update path; keep PostgreSQL lock timeouts.
- If schema/database behavior changes: mandatory real SQLite, MySQL >=5.7.8, PostgreSQL >=9.6, fresh + released-version upgrade and twice/idempotent migration checks; report exact versions/commands/results. Local-only focused tests do not establish cross-DB compatibility.
- Authentication changes follow OWASP Authentication and Session Management guidance, ASVS v5.0.0; server-side validation, replay/expiry/bypass tests, single-use proof and secret-free audits. Do not claim ASVS compliance without evidence.
- UI follows `web/AGENTS.md` and the project shadcn skill: reuse business components, 7 locale files, desktop/mobile light/dark Playwright via existing E2E helpers, no fixed sleep.
- Do not change billing or derive/forward billing multipliers as incidental quota work. If a billing rule gate is triggered, read `.agents/rules/billing.md` in full before planning/review.

## Initial worktree evidence

- Branch `feat/multi-2api-cnb-org-20261217`, baseline HEAD `8c72298c483f2b5d379a11023d5363f5a250f11f` (same as origin/main), initially clean. Only the task PRD was then updated with this checkpoint.
- Existing generic importer already handles cnb2api-panel, CodeArts, CodeBuddy and ZCode with encrypted Account storage, partial failures, masked UI projection and ZIP checks. `platform2api-snapshot` is explicitly unsupported in both controller and service; no CNB card/registration UI exists in the inspected paths.
- `/api/account/*` currently uses `DisableCache + RootAuth`; its POST write group has critical and per-user throttles. There is no canonical CNB callback in `router/api-router.go` at baseline.
- Existing account test files are `service/account_data_test.go`, `controller/account_test.go`, `router/access_token_scope_test.go`, frontend `web/src/features/accounts/components/__tests__/account-credential-files.test.tsx`, `account-management.test.tsx`, and E2E `e2e/web/tests/account-credential-files.spec.ts`. Extend suitable tests and consolidate regressions.
- Prior CNB source handoff `E:\MyNewProjects\Temp\new-api-codex-pf-handoff-20261209\pW-cnb-handoff-20261213.md` confirms the one-time token display, proof bound to expected generation, exact raw response and decimal-string revision contracts, and explicitly warns that route mounting + AutoMigrate + frontend API/type wiring are all required for a real release.
