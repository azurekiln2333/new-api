# Implement — unified Phase 1 channel egress

## Ordered work

1. Record the scope in `reports/` and verify the current proxy/Mihomo baseline against `origin/main`: existing managed-proxy routes remain `RootAuth` + `DisableCache`; no existing channel proxy behavior is removed.
2. Add `EgressGroup` and `EgressGroupMember` models with cross-dialect-safe indexes, registration in the existing migration list, transactional CRUD and instance projection/refresh. Add one focused model test covering fresh/second migration, idempotent instance refresh, stale/online eligibility and group membership.
3. Add the typed Phase 1 channel setting fields and normalization/validation in `relaykit/dto/channel_settings.go`. Add DTO tests for omitted/default/direct/include/exclude, bounds, duplicates and invalid refs. Keep relaykit independent and verify only with its own lightweight build at integration time.
4. Add a read-only egress snapshot/selector service. It must resolve current node compliance and eligible targets without SQL writes or shared-config row locks. Add focused tests for direct/include/exclude, group expansion, stale/disabled members, current-node direct path, deterministic target selection and zero-target fail-closed.
5. Add the internal HMAC relay protocol and endpoint under a dedicated controller/service file. Implement timestamp + single-use nonce + source/target/channel binding + hop limit + method/path/body digest + strict SSRF/origin validation. Stream response chunks with `http.Flusher`, propagate cancellation and bound one pre-dispatch alternate target. Add one relay test file or extend the existing relay/controller test file with all security and SSE cases.
6. Integrate egress resolution at the actual outbound channel transport boundary used by HTTP/SSE management and relay requests. Preserve the existing ingress capacity, billing, logging and retry context exactly once; do not touch billing files. Keep WebSocket explicitly unchanged unless the design review expands it.
7. Add root management routes and channel configuration API persistence using the existing locked channel update/publication path. Ensure omitted settings preserve the locked value and explicit direct clears the policy. Keep management routes uncacheable and root-only.
8. Add the Phase 1 IP/出口 page and channel editor section using existing components. Add all seven locale entries and focused React tests for selection/validation/empty warning. Add a real Playwright spec or extension under `e2e/web/tests/` using existing auth/API helpers; no database fixture shortcuts.
9. Read `design-proxy-mihomo-egress.md` and `design-node-egress-relay.md` when p45 produces them. Adapt only if they tighten the contract; record any deviation in `reports/` and preserve the Phase 1 boundary.
10. Run only `git diff --check` and touched-package `go vet` locally. Do not run full build, full tests, dependency installation or Playwright locally. Write the external handoff with exact changed files, tests added, commands run, unresolved hosted checks, and final `STATUS: DONE`.

## Review gates

- Before edits: inspect all current callers of `GetRelayHttpClientWithProxySettings` and channel setting persistence.
- Before integration: verify no `SELECT FOR UPDATE` or synchronous DB write was added to the relay hot path; verify no billing file changed.
- Before handoff: inspect diff and test names for observable behavior, HMAC secret/log redaction, SSE flushing, cancellation and fail-closed behavior.
- Codex p45 performs independent bug-only review after this handoff; integration coordinator runs real SQLite/MySQL/PostgreSQL, Redis, frontend, browser and release checks.

## Rollback

If relay integration is not safe, retain the data model, management UI and setting validation behind `direct` default, and leave the existing legacy transport unchanged. Remove only the egress resolver invocation and internal endpoint registration; do not remove additive tables or proxy/Mihomo baseline behavior without a separate migration decision.
