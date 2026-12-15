# Design — frozen native quota slice and canonical CNB continuation

## Authority and boundary

Only product tree: `E:/MyNewProjects/Temp/new-api-multi-2api-credentials-20261212`, HEAD `a95868acc63e652194a3be3e25452d174040b905`. Coordinator `wAC:pR` owns Git writes, test-first hosted red/implementation integration, verification scheduling and release. Preserve all retained WIP. No changes in the unified Accounts/multi-CPA owner's tree, UI, common account creation model, withdrawn authorization seams or unrelated defaults.

This tranche extends already existing provider-file import/export contracts; it does not replace them with the original PRD's earlier unified-import-route proposal. The frozen external `p2-import-quota-http-v1.md`, v2 and later v3 proof clarification remain authoritative for existing source paths, selected IDs, raw provider document round-trips, Sub2API and CPA. The new user policy for ordinary create/update/import belongs exclusively to `feat/unified-accounts-multi-cpa-20261213`; do not add an obsolete proof gate here.

## Frozen slice A

Seven production paths: `service/account_credential_files.go`, `account_credential_native.go`, `account_provider_quota.go`, `account_provider_quota_fetch.go`, `account_organization.go`, `account_usage.go`, `account_view.go`. Twelve deterministic regressions extend the existing `service/account_data_test.go`. External immutable freeze records exact SHA256, byte counts, test names, expected baseline failures and explicit unrun gates. Formatting is the only executed Go tool; it is not a build or test.

- Source JSON remains the current row-bound encrypted Credentials document. CNB validation derives only safe typed org/repo/endpoint/upstream-mode/registered-at metadata and does not rewrite aliases, unknown fields, exact numeric lexemes or source export shape.
- CodeBuddy UID parsing retains exact integral numbers; email fallback trims nickname for the upstream canonical-identity comparison without rewriting the raw `.info` document. Four fixed product/region profiles remain separate; domain/JWT issuer are routing hints, never verified identity.
- Optional `quota_buckets` is additive to existing Claude/Codex fields. Pointer numeric values preserve explicit zero; unknown and unlimited contain no guessed quantities. Native quantities are display-only, not gateway billable Usage, wallet quota or settlement.
- CNB exact subtraction occurs before milli/seconds unit conversion; credits, development core-hours and CI core-hours remain separate. Required credit data failures are errors; absent optional resource pairs do not become zero. CodeBuddy segments preserve zero, precedence, expiry, stable package-bound identities and partial truncation.
- Fetching uses fixed provider-owned HTTPS hosts, TLS verification, deadlines, response bounds, no redirects/retries or source-controlled destinations. Current encrypted credentials are used. Proxy-bound/pending-proxy accounts fail closed. Existing exact-identity usage CAS rejects obsolete responses.
- CNB organization projection selects one cached organization grant, never sums duplicate account snapshots; conflicting live endpoints are explicit conflicts. Safe labels are reconstructed instead of reflecting provider strings. No frontend cards or organization HTTP routes are delivered by this service-only projection.

Slice A does not provide canonical workspace registration, enrollment, rotation, channel publication, wake/check-in, CodeArts/ZCode collectors, platform2api snapshot support or OAuth engines. Those parent requirements remain open.

## Continuation B — canonical CNB callback

Read external `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/cnb-canonical-registration-contracts-pW-20261212.md` and relevant complete upstream/host source before coding. Minimum frozen wire: exact POST `/api/account/cnb/register`; only `X-Reg-Token` identifies the existing integration; bounded strict `{uri}` body; top-level `ok:true` plus `account_id`, `org`, canonical `endpoint`, Unix-second `registered_at`, decimal-string `revision`. No `/register` or `/ops/register*` aliases and no changes to user/SPA registration.

The actual workspace sender uses `{{port}}` and requires top-level `ok`. Resolve template only with server-owned validated port (default source port 9001), then validate strict HTTPS CNB origin. Imported metadata normalization in slice A remains unchanged; the callback has its own stronger request contract. Text allowlisting is not a complete network SSRF control; any eventual probe must also validate/pin public resolved addresses, verify TLS and reject redirects/proxy bypass.

Use feature-specific files instead of modifying generic Account/create/import. Model shape and engine/binding hooks are recorded externally before implementation: unique canonical organization identity referencing an existing local Account, keyed token verifier, credential generation, endpoint revision, registered_at, bounded relay receipts and durable publication/probe obligations. Preserve duplicate imported account rows; reject ambiguous provisioning rather than choose or overwrite one. No offline-import auto-enrollment.

Authentication reads a bounded token, derives a stable-secret keyed fingerprint for lookup and limiter keys, and compares fixed-length verifier bytes in constant time. Independent IP plus token throttling must be enforced across serving nodes and fail closed if its shared authority is unavailable. Never retain usable tokens in keys, audits, generic responses or error logs.

One short transaction locks owning integration and exact account identity, rechecks current token/generation after body read, advances changed-endpoint revision, updates registered_at, receipts and durable sanitized audit/obligations together. Audit failure rolls everything back. Rotation uses the same lock and generation fence. Same-URI keepalive is reusable and preserves endpoint revision/health; disabled/quota-paused remain untouched. Postcommit probe/publication work uses committed account + endpoint revision + credential generation and never holds a gin.Context or network operation under SQL locks. Do not acknowledge node publication before application.

Optional relay metadata is one complete valid v1 envelope or absent; old/duplicate receipts acknowledge without changing or probing, bound to credential generation. Old upstream relay sender remains incompatible with canonical paths; no alias workaround or unapproved outbound fanout.

## Ownership

- Generic account creation/update/import proof changes, multi-CPA and UI: unified owner, not this tree.
- Shared `router/api-router.go` one registration call and `model/main.go` migration wiring: root integration, not wholesale file transplantation.
- Account-pool/channel binding/publication/health recovery: existing binding owner; provide committed CNB snapshot/invalidation seam rather than editing its tree.
- Unified enrollment lifecycle: pT; provide CNB observation/generation hook, not a second OAuth/flow store.
- Independent CNB files and consolidated regressions: this backend owner after contract reads/design, preserving slice A freeze.

## Security and rollout gates

Read OWASP Authentication, Session Management, CSRF, Secrets Management and ASVS 5.0.0 V6/V7/V8/V11/V13/V16 as applicable. Focus: backend token validation/revocation, exact authorization, cryptographic randomness/storage, secret-free audit, failure atomicity and bounded safe errors. No full compliance claim without execution.

Root runs focused checks through approved wrapper only, then real SQLite/MySQL/PostgreSQL fresh + actual released-upgrade + repeated startup/migration, Redis shared limiter, Linux race and independent review. Record versions/commands/results. A compile-red from new DTO symbols is not a behavioral baseline failure. Slice A is additive without new schema; continuation B's schema is an independent release gate. Rollback removes only new adapter/callback wiring and retains encrypted existing account data and frozen source-format exports.
