# Implementation plan: site-model review for blocked-word hits

Task: `.trellis/tasks/12-10-site-model-moderation`
Status: implementation approved by user on 2026-12-11. Implement the complete PRD/design/plan scope in the assigned worktree. Do not create extra scope or wait for another authorization.

## 0. Scope guard and implementation ownership

- Preserve the existing `request-filter` keyword/rule behavior, the seeded `违禁词` instance, the preset file, and the existing `content-moderation` OpenAI moderation protocol.
- Production implementation will be owned across the request-plugin host, relay callback, secret persistence, built-in plugin, audit projection, frontend editor/log display, API contract files, and tests. No new database table or column is planned.
- The review key is a write-only host secret. It must not be passed in `ctx.config`, returned in a root instance response, placed in `RequestPluginRecord`, `RequestPluginStep`, `reportRecord`, `LogOther`, process logs, SQL traces, errors, or frontend state after save.
- The internal review path is server-created only. A caller-controlled header, URL, body member, model name, token string, or browser field must not activate the bypass.
- The review call uses the normal relay and billing path under the review token owner, with retry budget zero and a server-enforced cap of one actual upstream dispatch across every retry layer. The reviewed request keeps its own billing context and receives no review quota.

## 1. Red tests first: existing files and exact regression intent

Write the failing tests before production changes. Each test below belongs in an existing suitable file; do not create several backend test files for one feature.

### 1.1 Built-in plugin behavior (`plugins/request_plugins_test.go`)

Extend the existing request-plugin test file around `TestRequestFilterPlugin`, `TestRequestFilterKeywords`, `TestRequestFilterLegacyCheckedText`, `TestContentModerationPlugin`, and `TestContentModerationLongText`.

Add focused cases, using a fake registered review callback rather than a network mock:

1. `TestRequestFilterReviewRejectsKeywordHitWhenModelVerdictsViolates`
   - Before change: `request-filter` has no review configuration or host utility; the local hit rejects immediately and no review verdict/metadata exists.
   - After change: one local user-text hit invokes the callback once, the strict verdict is accepted, and the result is `reject` with the stable review rejection code/message contract and fixed category metadata while matched keyword findings remain unchanged.
2. `TestRequestFilterReviewAllowsKeywordHitWhenModelVerdictsAllowed`
   - Before change: the local hit rejects; after change with review enabled, the request continues unchanged for `allowed`.
3. `TestRequestFilterReviewSkipsCleanRequests`
   - Before change: no review utility exists; after change, a clean request has zero callback calls and no review record.
4. `TestRequestFilterReviewUsesConfiguredTriggerAndTextScope`
   - Before change: system/tool/result text is locally checked but has no second-stage source policy; after change, default user_text skips a system/tool-only review and continues the request unchanged, all_checked reviews it, last_user and all_user select expected tagged segments, and user-attached document text participates as user text.
5. `TestRequestFilterReviewStrictlyParsesVerdicts`
   - Before change: no verdict parser. After change, accept one exact verdict JSON object with whitespace or a single code fence. Prose, extra/missing fields, wrong pairing, unknown category and malformed output map to invalid_verdict and the default reject policy.
6. `TestRequestFilterReviewFailurePolicies`
   - Before change: callback failures do not exist; after change, timeout, HTTP/transport error, quota error, too-long text and invalid verdict each follow the configured policy, with all failure policies defaulting to reject, and no provider text leaks.
7. `TestRequestFilterReviewDoesNotReviewTheReviewCall`
   - Before change: no internal call; after change, a synthetic review relay call has the server marker and the request-plugin plan executes no request-processing instance. A normal request using the same model/key without the marker still executes the ordinary plan.
8. `TestRequestFilterReviewPreservesDisabledBehavior`
   - Before change: this is the current contract; after change, review-disabled instances still reject local hits exactly as before and perform zero review calls. Include the seeded configuration shape without modifying the preset list.
9. `TestRequestFilterReviewBoundsPromptAndUsesFixedSampling`
   - Before change: no host request; after change, the callback input contains `stream:false`, `max_tokens:32`, `temperature:0`, the configured model/prompt, no client metadata, and over-limit selected text becomes `too_long` rather than silent truncation.

Keep the existing content-moderation tests green. Add only a regression proving that configuring the chat-review feature on `request-filter` does not alter `content-moderation`'s `/v1/moderations` protocol or failure behavior if needed.

10. TestReviewHardCapAllowsAtMostOneUpstreamDispatch: force the first review dispatch through a retryable channel error; assert no second channel/adaptor dispatch occurs while ordinary client retry behavior remains unchanged.
11. TestReviewCacheAndPerUserRateLimit: identical text/config reuses a digest-only verdict for 10 minutes; model/prompt/policy changes miss the cache; the 31st actual review call by the originating authenticated user within a rolling minute becomes fixed rate_limited and follows the default reject policy.
12. TestReviewDryRunNeverDispatchesOrBills: saved and unsaved dry-run return a fixed dry_run review failure without relay dispatch or quota charge.
13. TestReviewPromptNeutralizesDelimiterBreakout: case/whitespace variants of opening and closing tags are neutralized under a fresh per-call unpredictable delimiter.
14. TestReviewThinkingOffAndJSONModeWhereSupported: supported provider/channel paths receive no-thinking and JSON-mode controls; unsupported paths still use the strict parser.
15. TestReviewFailureMetadataIsAdminOnly: reviewer metadata is absent from public/user projection and present only in administrator details; existing matched-word visibility remains unchanged.
16. Validate the 20 allowed / 20 violating synthetic evaluation fixture in CI without network calls.

### 1.2 JS host contract (`pkg/jsplugin/engine_test.go`, `pkg/jsplugin/config_schema.go` coverage)

Extend existing engine/host utility tests:

- `TestEngineReviewModelUtilityStageAvailability`: red before the utility exists; then verify it is available only to ingress/egress, unavailable in request/outbound/reply/report/validateConfig, receives no secret argument, and returns fixed error classes.
- `TestEngineReviewModelUtilityBoundsAndCapability`: verify endpoint allowlist, text-size bound, response-size bound, timeout context and capability probing. The test callback must assert that the API key is supplied only by the host callback layer.
- Extend config validation coverage to prove the review schema defaults are applied and conditional fields are validated without placing the plaintext key in the JS config passed to a hook.

### 1.3 Request-plugin plan and audit (`relay/requestplugin/requestplugin_test.go`)

Extend existing `TestPlanScopeOrder`, `TestStageGuardsAndFailures`, `TestPublicRecord`, `TestReportSuccess`, and `TestReportResponses`:

- `TestReviewCallPlanIsEmptyForServerMarker`: red before the marker/plan gate; then assert no stage/reply/report instance runs for the synthetic review context.
- TestReviewMetadataIsFixedAndRedacted: fixed model/verdict/category/failure exists only in administrator records; public/user/report projections receive none, and all projections exclude selected text, prompt, key, raw output and provider errors.
- `TestReviewRecordKeepsMatchedKeywordProjection`: assert `request-filter` keyword-list words retain their existing public projection and are not replaced by reviewer text.
- `TestReviewLogMetadataIsAdminOnly`: extend the existing report/log fixture to verify review-call markers survive root/admin projection and disappear from user projection.
- `TestReviewCallDoesNotReuseOriginalBillingContext`: use a fake review callback or synthetic billing fixture to assert review owner/token identity is distinct and no review quota is attached to the original request.
- `TestReviewDeduplicatesAcrossLateIngressAndEgress`: red before request-local state exists; then repeated identical instance/config/text calls produce one callback invocation, while a changed selection produces a separate bounded call.

### 1.4 Secret persistence and API (`controller/task_plugin_test.go`, `model/option_upsert_test.go`, `model/log_format_test.go`)

Extend existing request-plugin API tests (`TestRequestPluginInstancesAPI`) and option/log tests:

- `TestRequestPluginSecretIsWriteOnlyAndPreservedOnBlankEdit`: red before the secret envelope and configured-state projection; then root save encrypts, root GET does not return plaintext, non-root GET remains redacted, blank edit preserves the prior secret, and explicit clear removes it.
- `TestRequestPluginSecretWriteFailureDoesNotPublishPlaintext`: use the existing database/error fixture style; assert failed persistence does not publish the plaintext in memory or logs.
- `TestRequestPluginSecretEnvelopeRoundTrip`: cover wrong/stale key, malformed envelope, nonce/authentication failure and stable-secret absence with fixed safe errors. Do not log secret values in assertions.
- Extend `model/option_upsert_test.go`'s database-matrix style for the request-plugin option transaction. The feature has no schema migration, but the durable encrypted JSON shape and atomic publication still require SQLite, MySQL and PostgreSQL.
- Extend `model/log_format_test.go` role projection tests for `review_call` and ensure no secret-bearing value survives any log projection.

### 1.5 Frontend unit/component tests (existing files)

- Extend `web/src/features/task-plugins/__tests__/request-plugin-config-form.test.tsx` with review fields: password input hides the key, empty edit preserves the configured state, review-enabled conditional fields appear, timeout/failure/trigger/text enums render, and review prompt uses the existing textarea/editor behavior.
- Extend `web/src/features/request-processing/__tests__/request-processing.test.tsx` to assert the settings page can edit a review-enabled instance without displaying the stored key and sends the write-only/configured representation expected by the API.
- Extend existing request-plugin-record component tests: fixed model/verdict/category/failure is visible only in administrator details, absent for ordinary users, and no prompt, text, key or raw output is displayed.
- Reuse `PasswordInput`, `RequestPluginConfigForm`, `RequestPluginRecord`, `StatusBadge`, `DetailRow`, existing i18n and formatting helpers. Do not create a duplicate settings or record component.

## 2. Production implementation sequence

Implement in this order after the red tests exist.

1. **Secret envelope and API boundary**
   - Add a small host-owned authenticated-encryption helper using a stable operator secret; do not use the process-random fallback for an enabled review instance. Use a random nonce and a versioned envelope; errors are fixed and value-free.
   - Extend request-plugin instance normalization and update/get handlers. Split review key input from ordinary plugin config before JS `ValidateConfig`; preserve existing ciphertext on an empty edit and support explicit clear.
   - Persist the complete option transaction with a discard GORM logger, publish only after commit, and keep the secret out of request-plugin list responses except for a boolean configured marker. Keep the option JSON shape backward-compatible for review-disabled instances.
   - Production files: `common/` secret helper or existing crypto boundary, `controller/request_plugin.go`, `setting/request_plugin_setting/config.go` only if a host-only field is required, and the minimal `model/option.go` persistence helper. No table/migration.

2. **Host utility and callback registration**
   - Add the JS-facing `utils.reviewModel` host function beside existing `utils.fetch`/`utils.paramOverride` injection. Enforce stage availability, capability probe, fixed argument shape, input/output bounds and fixed errors.
   - Add a `ReviewModelFunc` registration point in `pkg/jsplugin` analogous to `ParamOverrideFunc`; the root relay package registers the implementation during initialization. Do not import root packages into `pkg/jsplugin`.
   - Add request-local review state outside pooled JS runtimes. The state stores only fixed verdict metadata and a digest, never selected text or key.
   - Production files: `pkg/jsplugin/utils.go`, `pkg/jsplugin/transform.go`, `pkg/jsplugin/engine.go` only as needed for host wait/clock behavior, `pkg/jsplugin/fetch.go` only for shared bounded transport helpers, and `relay/requestplugin/` callback/state files.

3. **Synthetic normal relay and recursion gate**
   - Build the internal review request from the decrypted host secret and review token owner. Use the existing auth/distributor/channel setup and ordinary text relay/adaptor/billing path, never public loopback or the original user identity. Set retry budget zero and enforce one actual upstream dispatch across gateway/channel/adaptor retry handling.
   - Mark the synthetic context before `NewPlan`; make `NewPlan` return no request-plugin plan for that marker. Guard the marker with an unexported context key and a constructor only callable by the host callback.
   - Mark review logs with fixed administrator-only metadata at the log construction boundary. Public/user projections omit verdict, model, category and failure fields while retaining current matched-word visibility. Ensure consume/error logs receive redacted data.
   - Production files: `relay/requestplugin/plan.go`, `relay/requestplugin/relay.go`, `relay/requestplugin/param_override.go` or a sibling callback registration file, `controller/relay.go` only for the internal entry point, `middleware/auth.go`/`middleware/distributor.go` only for the synthetic-path hook needed to use the existing owner/token flow, and `service/log_info_generate.go`/`model/log.go` for fixed admin metadata.

4. **`request-filter` two-stage policy**
   - Extend `configSchema` with review fields and defaults. Keep the review key host-only and remove it from the JS-visible normalized config before hook execution.
   - Refactor the existing collector into tagged segments without changing the legacy corpus, order, attachment-read timing or local findings. Keep `firstMatch` behavior and existing disabled/review-off result byte-for-byte compatible.
   - On a local hit, determine whether the source matches reviewTrigger. If it does not, continue unchanged without a review call. If it does, select text by reviewText, call utils.reviewModel, parse the strict verdict and apply the configured policy.
   - Never include selected text in a returned record or thrown error. Do not use module globals for request state.
   - Production file: `plugins/tasks/request-filter/plugin.js` only; preserve `plugins/tasks/content-moderation/plugin.js`, preset words and migration.

5. **Record contract and frontend**
   - Add fixed `review` fields to the backend relay common record/step structures and the frontend types. Update caps/projection tests.
   - Render fixed model/verdict/category/failure metadata only in the administrator-gated detail component. Keep every public/user projection free of review metadata and preserve current matched-word visibility.
   - Add i18n keys to all seven locale files during implementation using the i18n workflow. Do not add docs files under `docs/`.
   - Production files: `relay/common/request_plugin.go`, `relay/requestplugin/record.go`, `relay/requestplugin/plan.go`, `service/log_info_generate.go`, `web/src/features/usage-logs/types.ts`, `web/src/features/usage-logs/components/request-plugin-record.tsx`, relevant locale files.

6. **API contract synchronization**
   - Update `docs/plugin-api/v1.md`, `docs/plugin-api/v1.d.ts`, and any schema/host capability declarations so the new additive utility, its stage rules, bounds, fixed error classes and secret exclusion are consistent. This is implementation work; this planning session only inspected those files.
   - Ensure old plugins load unchanged and review-disabled request-filter instances behave unchanged on older stored configurations.

## 3. Frontend/E2E implementation

If the admin settings are changed, add one focused Playwright spec under `e2e/web/tests/`, reusing the existing helpers:

- `request-plugin-review.spec.ts`: `loginAsRoot(page)`, open Request processing, add/edit a request-filter instance, verify review fields and password masking, save a configured key through the UI, reopen and verify the key is not displayed, submit a blank edit and verify the configured state remains, and verify the review record projection does not show prompt/key text. Use `apiRequest` only for same-origin fixture setup and cleanup; never print or persist credentials.
- Add the spec to the existing Playwright selection if CI's changed-file selection requires explicit registration. Do not add a second E2E file for the same settings behavior.
- Existing component tests remain the fast red/green gate; Playwright verifies browser-visible behavior and the write-only secret contract.

## 4. Validation order and required commands

### Hosted validation

Root validates focused backend, frontend and E2E cases through the repository GitHub Actions jobs, including the database matrix. Do not run product commands locally.

### CI-equivalent jobs

The final PR head must pass all three required CI areas from `.github/workflows/ci.yml` plus the browser job:

1. `backend`: Go formatting gate, root vet/build/test, and independent `relaykit`/`tokenkit` checks if their files are touched.
2. `relay_policy_integration`: request-plugin, log, billing, option and policy tests, plus real database matrix.
3. `frontend`: Bun install, build, `bun check -b`, changed-file lint and frontend tests.
4. `End-to-end (Playwright)`: E2E typecheck, Chromium install, focused request-plugin spec, smoke/full browser suite as CI selects it.

### Three-database validation

No schema migration is planned, but the request-plugin option write/reload and encrypted JSON shape affect database persistence. Before implementation is considered complete, run real SQLite, MySQL and PostgreSQL instances, including the supported minimum MySQL 5.7.8 path used by CI:

- fresh database startup/migration twice;
- representative existing option row containing a review-disabled instance upgraded to the new code;
- save encrypted review key, reload, edit with blank key, explicit clear, malformed envelope and failed transaction cases;
- assert plaintext is absent from option/query/debug logs and API projections;
- verify sync publication and subsequent request execution after reload;
- cover the separately configured log database only for review-call admin metadata and redaction if that log path is shared.

Use the exact CI commands and DSNs from `.github/workflows/ci.yml` rather than mocks. Record engine versions, commands and results in the final implementation report. If any engine is unavailable, report it as an explicit blocker; do not claim database compatibility.

## 5. Rollback points and review gates

1. **Before host API publication:** revert only the new callback/utility and leave the old request-filter source active; review fields remain disabled.
2. **Before enabling any instance:** validate secret preservation, recursion gate, strict verdict parser, fixed audit projection and review-owner billing in focused tests.
3. **Gray rollout:** deploy disabled, then enable one scoped instance with default reject policies; an administrator may explicitly choose allow. Observe latency, usage and administrator review logs.
4. **Rollback:** disable review first. If the plugin source must roll back, remove or disable review fields before activating old code; do not expose the encrypted member to old JS. Retain no plaintext migration artifact. The plugin registry's incumbent-generation behavior remains the fallback for failed plugin publication (`pkg/jsplugin/registry.go:283-357`; `pkg/jsplugin/routing.go:587-716`).
5. **Final independent check:** a fresh Pi session reviews the final diff, test names/results, secret/log redaction, recursion/bypass boundary, billing ownership and the three-database evidence before the task may be approved for implementation completion.

## Phase 1.4 resolution — 2026-12-11

Implementation is approved. Retry budget is zero with a server-only hard one-dispatch cap; review metadata is administrator-only; a hit outside the configured trigger proceeds unchanged. The general-chat-model safeguards are mandatory. Dry-run remains unbilled and suppresses review dispatch with fixed dry_run metadata. All product verification commands above run only in GitHub Actions. The worker releases tests then immediately continues implementation; root owns test-first push order.

common/secret_box.go is exclusively owned by account-store (p2). Reuse its agreed interface after release; do not edit or duplicate that helper. Continue independent moderation paths while its owner completes it. Credential-bearing Playwright cases disable trace/video/screenshots and never expose the request key in assertions or artifacts.
