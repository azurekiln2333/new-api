# Proxy management scope policy and unified channel egress

## Goal

Deliver Phase 1 of the p45-approved unified IP/egress architecture: a root-only IP/出口 page backed by stable endpoints, region groups and channel direct/include/exclude policy, with fail-closed internal HTTP/SSE egress. Preserve the legacy channel `proxy` URL and the existing managed proxy/Clash/Mihomo implementation. Phase 2 integrates ordinary proxies and Mihomo nodes into the exact same three-table endpoint/group model and page.

## Requirements

- Add exactly these additive tables:
  - `egress_endpoints(kind, source_key)` with stable numeric endpoint ID and unique `(kind, source_key)`. Kinds: `cluster_node`, `proxy`, `mihomo_node`.
  - `egress_groups` with stable ID, exact unique identity/name key, enabled state and revision.
  - `egress_group_members(group_id, endpoint_id)` with unique pair. Endpoints exist independently and may be ungrouped or belong to multiple groups.
- `member:<id>` always references `egress_endpoints.id`, never a group relation row. `system_instances` remains the sole runtime source for node heartbeat/health/exit metadata. Phase 1 registers cluster-node identities idempotently; stale/missing nodes remain visible but unavailable and referenced. Dedicated relay address must be explicitly published/trusted; never infer from Host, public IP, ingress Host or DNS A records.
- Add root-only, uncacheable endpoints under `/api/proxy/egress`: GET endpoints, GET groups, POST groups, PUT groups/:id with `expected_revision`, DELETE groups/:id with `expected_revision`, and bounded server-side endpoint test. Decimal IDs are serialized as strings. Group writes validate all references and channel bindings transactionally; a bound group cannot be deleted/disabled/emptied. Omitted endpoint_ids preserves; explicit [] clears only when allowed.
- Add `ChannelSettings.egress_node_mode` (`direct`, `include`, `exclude`) and `egress_node_refs` (`member:<endpoint-id>`, `group:<group-id>`). Expand group refs, deduplicate by stable endpoint identity, then apply exclusions. Keep old `proxy` string and normal channel behavior. `Channel.MergeSettingPatch` must preserve omitted egress restriction fields when older clients replace settings; only explicit `direct` clears the restriction and refs.
- Include/exclude references must be syntactically valid, bounded (max 128 refs, 32 bytes per reference), canonical positive decimal IDs and resolve to compatible existing endpoints/groups. Missing refs, policy/group revision conflict, unknown node identity, unavailable dedicated relay address and unsupported WS/provider-SDK transport fail closed before dispatch.
- At request execution, ingress owns channel/key selection, authorization, one concurrency lease, quota/billing, logs and retries. Direct/compliant ingress uses the existing channel proxy path. A noncompliant ingress relays to an eligible healthy online endpoint. If none exists, return diagnostic 503; never send direct from the disallowed node.
- Internal relay uses HMAC-SHA256, bounded timestamp and single-use replay nonce, source/target/channel/request binding, strict SSRF/origin validation, and redacted logs. Internal request carries hop=1; receiving node consumes the hop and cannot relay onward. Alternate target is permitted once only when transport positively proves zero request bytes were written. Ambiguous dispatch, HTTP response, body failure, policy/version conflict never retries at relay layer.
- Preserve method/path/query/required headers/body. SSE response is streamed with immediate Flush, without full buffering. Cancellation closes both request/response streams. Relay node never runs distributor, billing/quota, duplicate logs, channel retry or a second admission.
- Add backend regressions for endpoint identity/group relationships, idempotent runtime projection, patch omission/explicit direct, include/exclude overlap, stale/unavailable/fail-closed, auth/HMAC/replay/hop/SSRF, zero-byte alternate retry, SSE first frame/cancellation and legacy proxy compatibility.
- Add channel configuration UI and the endpoint/group/IP page using existing business components; 7 language files and real Playwright cases accompany the user-visible flow.
- Phase 2 reuses the same `egress_endpoints`, `egress_groups`, `egress_group_members`, IDs and page for `proxy`/`mihomo_node`; keeps old channel `proxy`, adds managed mode/ID without writing resolved secret URLs to channel JSON, and covers fallback/group conflicts/double proxy.

## Acceptance Criteria

- [ ] Existing managed proxy CRUD, Clash import, optional Mihomo settings/sync, account proxy selection, root-only/DisableCache policy and legacy channel proxy regressions are preserved.
- [ ] `/api/proxy/egress/endpoints` lists all cluster endpoints including ungrouped ones; online eligibility comes only from current `system_instances` state plus explicit dedicated relay readiness/address.
- [ ] Group CRUD/membership is revision-checked, secret-free, transactionally consistent with channel references, and does not change endpoint identity when moved between groups.
- [ ] Old clients omitting egress fields cannot erase a saved include/exclude policy; explicit direct is the only clearing path.
- [ ] `member:<id>` selects endpoint IDs independent of group; group expansion/exclusion deduplicates endpoint identities before policy filtering.
- [ ] Include/exclude uses only online healthy eligible endpoints; no eligible endpoint fails closed with no direct upstream request on the disallowed ingress.
- [ ] Relay is single-hop with hop=1, exact HMAC/replay/channel/target validation, SSRF rejection and no second ingress billing/concurrency/log write.
- [ ] An alternate node is attempted at most once only with positive zero-bytes-written evidence; SSE streams the first frame without buffering and cancellation aborts both legs.
- [ ] Restricted WS/provider-SDK paths fail closed until explicitly integrated.
- [ ] Phase 2 can add proxy and Mihomo node kinds into the same three-table model/page; no replacement of old `proxy` field is required.
- [ ] Locally: only `git diff --check` and touched-package lightweight vet. Full builds, database matrix, real Redis, browser and release are integration CI gates.

## Constraints

- Work only in assigned worktree; Pi does not perform Git writes.
- Path-scoped `git grep` / `git ls-files` only; no whole-repo/Temp scans, `rg.exe`, or `fd.exe`.
- No dependency installation, local rebuild/full test, or unrelated refactoring.
- No billing source changes; no credential/secrets in API responses/audits/logs.
- Preserve protected project identities and SQLite/MySQL/PostgreSQL compatibility.
