# Design — unified Phase 1 channel egress

Authoritative architecture: `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/design-proxy-mihomo-egress.md` §§2–4 (p45, STATUS: DONE). This task follows that contract. The dedicated node relay design is read when published; no alternate wire protocol is invented in parallel.

## Boundary and baseline

The baseline is `8c72298c483f2b5d379a11023d5363f5a250f11f`. It already contains managed proxies, Clash subscription parsing, authenticated optional Mihomo listeners, root/browser management, encrypted secrets and account proxy use. `router/proxy-router.go` already applies DisableCache before RootAuth; preserve it. Channel Key/user/group eligibility completes before egress selection. Region groups never grant model or user access. Existing `ChannelSettings.Proxy` stays compatible.

## Storage: three tables, independent endpoint identity

- `egress_endpoints`: GORM numeric id; `kind`, `source_key`, `enabled`, timestamps; unique `(kind,source_key)`. Kind is `cluster_node`, `proxy`, or `mihomo_node`. Cluster source is exact registered node name; external proxy source is decimal `Proxy.Id`; Mihomo source is decimal `ProxyNode.Id`. No duplicate projection of a Mihomo listener as an ordinary proxy. A group can contain the same endpoint as another group. `member:<id>` ALWAYS means an endpoint ID, including an ungrouped endpoint.
- `egress_groups`: id, name, canonical `name_key`, description, enabled, positive revision, timestamps. Canonical identity avoids engine collation surprises. Rename preserves id.
- `egress_group_members`: group_id and endpoint_id, unique pair plus endpoint_id index. Removing membership never removes endpoint identity.

No heartbeat, health, relay address or credentials are duplicated into these three tables. `system_instances` remains the sole runtime authority; absence, future/expired heartbeat or missing readiness makes a cluster endpoint unavailable. Background identity registration is idempotent and never overwrites root's enabled state. Missing runtime instances retain endpoint identities and exclude relationships. Public projections whitelist observed metrics and fixed unavailable classes; absent observations are null. Never expose arbitrary Info, boot_id or secrets.

Dedicated relay addresses are explicitly published by the owning node/config; never derive them from Host, public IP, incoming headers or A records. Unknown addresses remain unavailable. Resolve/expand all referenced groups/endpoints first, then deduplicate and exclude by endpoint identity before considering runtime health; overlap cannot reintroduce an excluded node.

## Fixed channel contract and patch semantics

`relaykit/dto.ChannelSettings` adds `egress_node_mode` and `egress_node_refs`, while retaining `proxy` unchanged. Empty legacy mode means default direct only on new/legacy settings. Accepted explicit modes: direct/include/exclude. Refs are `member:<positive endpoint ID>` / `group:<positive group ID>`, at most 128 input refs, each at most 32 bytes, canonical positive decimal within int64, deduplicated in input order. Include/exclude need at least one ref. Direct explicitly clears refs.

`model.Channel.MergeSettingPatch` merges against the freshly locked channel, not the pre-read snapshot. Older clients omitting both egress fields preserve the stored restriction even if they replace all other `setting` fields. Missing one policy field preserves its stored counterpart. Null/empty values do not implicitly clear a restriction; only explicit direct clears refs. Existing model-case null/inheritance and unrelated replacement semantics remain intact. All channel create/edit/copy/import/bulk callers share validation. Cross-site imported numeric refs cannot silently bind unrelated local IDs.

Missing/unresolvable/disabled/unsupported refs, policy/group revision mismatch, unknown current identity and unsupported WS/SDK transport paths fail closed before upstream dispatch. Configured offline nodes remain selected in UI and unavailable at runtime.

## Fixed management API

Mount `/egress` under existing `/api/proxy`, before numeric `/:id` routes. Keep DisableCache → RootAuth and browser/session-only route classification. Return standard response envelopes and decimal string IDs:

- GET `/endpoints`: page/page_size/kind/group_id/keyword, items/total. id,kind,source_key,name,group_ids,enabled,online,eligible,unavailable_reason,relay_url,exit_ip,region,latency_ms,checked_at,bound_channel_count.
- GET `/groups`: items with id,name,description,enabled,revision,endpoint_ids,eligible_count,bound_channel_count. Include offline member IDs.
- POST `/groups`: name,description,enabled,endpoint_ids; transactionally validate/create all.
- PUT `/groups/:id`: expected_revision; omitted fields preserve, explicit empty endpoint_ids clears; validate whole membership, binding and version before commit; increment revision.
- DELETE `/groups/:id`: expected_revision; referenced group cannot be deleted. A bound group cannot be disabled or emptied. Unused group deletes only its own links and row.
- POST `/endpoints/:id/test`: bounded server-selected destination test; never accepts a caller URL.

Serialise management mutation/binding checks so channel binding and group deletion cannot both succeed. Use existing session/proof/audit controls and secret-free transactional audit. Publish immutable snapshot only after commit; fail publication keeps revision unapplied. Request hot path has no SQL writes, shared configuration locks or frequent table scans.

## Relay execution boundary

Ingress alone owns auth, channel/Key selection, concurrency, quota/billing, logs and retries. At outbound HTTP/SSE transport, direct or a compliant current node keeps the existing channel proxy. A noncompliant node randomly selects a compliant online healthy endpoint with explicit trusted relay address. No valid candidate is a diagnostic 503, never an unrestricted local fallback.

Internal transport uses HMAC-SHA256, bounded timestamp, single-use nonce, source/target/channel binding, target-origin validation and DNS-pinned SSRF protection. The internal request carries hop=1. The receiver consumes that hop and never forwards to a third node. Only positive evidence that NO request bytes were written permits one alternate node; ambiguous errors, body errors, responses or version conflicts never replay at this layer. HTTP methods, query, required headers and body remain byte-preserved. SSE streams each chunk immediately with Flush; cancellation closes downstream/upstream bodies. Endpoint does not run relay business/billing/log handlers. Restricted WS/SDK paths remain rejected until explicitly integrated.

## UI and Phase 2

Extend `/proxies` in-place with cluster endpoints and region groups; retain all existing proxy/subscription actions. Use shared table/dialog/ConfirmDialog/multi-select primitives and current business wrappers. Adjacent to the legacy channel proxy field, add mode/ref controls; initialise, save/reopen, reset and stale async results follow current form conventions. Seven locales and real desktop/375px Playwright cases accompany the feature.

Phase 2 registers existing ordinary proxies and Mihomo nodes into the SAME endpoint identity/group APIs. It adds proxy_mode none/custom_url/managed_proxy plus proxy_id; old omitted mode derives from legacy proxy. Do not persist resolved secret URLs in channels. Validate mixed-group/double-proxy conflicts. Every backup/direct fallback must satisfy the current geographic policy. Mihomo absent keeps ordinary proxy, imports and startup functional; listener-only nodes unavailable. Reuse existing stores/parsers/sync rather than rebuild them.

## Verification and rollout

Pi writes focused model/DTO/relay/frontend/browser regression cases, formats Go, and runs only git diff --check and lightweight touched-package vet via the required wrapper. Full builds, real SQLite/MySQL/PostgreSQL fresh+released upgrade twice, Redis, browser and relaykit independent build are integration-CI gates, not local completion claims. Enable restricted policies only after every serving node recognises them; downgrade requires stopping restricted channels or moving traffic, never silent direct fallback.
