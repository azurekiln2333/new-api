# R5 fingerprint preview and R36 channel capability handoff

## Scope / state

Source-only research in `D:/My2KProjects/new-api`. R24 drafts and target checkout are untouched. Root accepted the bounded R5 preview contract and assigned fingerprint-only implementation to pJ; p5 now owns broader R36 planning. No local tests/builds/formatters/browser/database/install or Git/index operations were performed. Billing rules were read in full. OWASP Authentication, Session Management and SSRF Prevention guidance and official OpenAI Chat/Responses and Anthropic Messages API references were read from their official sites. This is not an ASVS compliance or executed verification claim.

## Source facts

- `controller/channel_fingerprint.go:fingerprintProbeRequest` currently has model, endpoint_type, count, token_budget. No preview API exists. `service.StartChannelFingerprint` calls `lmfp.Challenges` then immediately starts its bounded job. Job probes already retain actual prompt/output/parsed count. `runFingerprintProbe` currently uses `testChannel(...,-1)` and therefore does not bind an operator-selected Key.
- `pkg/lmfp/lmfp.go:Challenges` wraps pinned `github.com/Ikaleio/lm-detector/sdk/go v0.2.0` `GenerateChallenges`. Reuse these exact generated samples, not UI random examples or translated prompt replicas. Prompt text retained per sample is bounded to 4096 runes. Generation language details must be confirmed from the installed SDK before a five-language UI claim.
- Existing `POST /api/channel/multi_key/manage` action `get_key_status` returns masked `key_preview`, stable string `id`, `rev`, `index`, `scope_mode`, `models`, status and owner. It is multi-key only. It builds the selected channel's allocation projection/status list; it is not a full-channel list scan, but currently loads all that channel's allocations/budget views before paging. Do not call `/key` to render a dropdown.
- `GET /api/channel/:id` calls `GetChannelById(id,false)` and returns channel settings/type/models/channel_info without raw key. `clearChannelInfo` is not a broad secret scrubber; avoid copying unrelated header/plugin settings into new capability DTOs. `/api/channel/options` is bounded id/name/models and does not contain type/settings.
- `controller/channel-test.go:pinChannelTestKey` / `runChannelTest(channelTestSpec)` already accept stable allocation ID/revision and optional index consistency fence. Revalidate after capacity admission and on busy retry; no lock spans upstream I/O. R5 can call this existing internal spec path without editing channel-test.go.
- `relaykit/dto/channel_settings.go:SupportedEndpoints` is upstream capability declaration; empty means legacy behavior, not no client support. `common.ValidateChannelSupportedEndpoints` currently allows it on OpenAI/Azure/OpenAIMax/OpenRouter/Xinference; `messages` is currently verified only for plain OpenAI. Native Anthropic uses its own Messages adaptor and does not accept that declaration today.
- `relay/channel_endpoints.go:resolveTextUpstreamEndpoint` resolves per attempt from channel settings, client format, global prefer-Responses and passthrough. Messages-only OpenAI channel already converts client Chat/Responses to Messages. Responses compaction remains Responses-only. Request format is not synonymous with upstream dispatch protocol.
- `middleware/distributor.go:setSelectedChannelKey` pins credential/allocation and assigns one `channel.GetBaseURL()` to context; `RelayInfo.InitChannelMeta` snapshots it and resets attempt conversion state. `Channel.GetBaseURL` is currently one URL with default fallback, not a pool.
- `relay/diagnostic_text.go` preserves conversion/system-prompt, disabled-field filtering, outbound plugin, parameter overrides, finalizer and egress precedence. `fingerprintBoundedAdaptor` validates final shape after those stages and caps output to4096/one candidate/no added tools. Do not weaken it or settle twice.
- `middleware/console_forward.go` forwards console `/api` requests to configured master. Its process-local route matcher treats each `:name` as one nonempty segment, so `:job` versus Gin `:job_id` is **not a mismatch**. Existing registry remains process-local; forwarding disabled/misrouted/restarted nodes need honest unavailability, not automatic paid restart.

## Accepted R5 wire contract / implementation boundary

`POST /api/channel/:id/fingerprint/preview` (ChannelOperate + existing AdminAuth/origin controls) accepts:

```text
{ model, endpoint_type, count, key_entry_id?:canonical decimal string,
  expected_rev?:positive integer, key_index?:nonnegative integer }
```

Returns standard success envelope with:

```text
{ preview_id, expires_at:unix-ms, channel_id, model, endpoint_type, count,
  key_entry_id?, expected_rev?, key_index?,
  probes:[{id,prompt,expected_count}] }
```

- Generate actual SDK challenges once, no upstream/model-list/provider request. Preview owner is authenticated server user, never client-supplied. Registry stores exact challenges/context for five minutes, bounded globally and per owner; no durable prompt archive. Client may request another preview to reshuffle; it may not submit arbitrary prompts.
- Existing Start POST requires preview_id and the same frozen selection. Count omitted/zero normalizes to3. Key ID and revision travel together; index-only explicit selection is rejected. Automatic selection sends no pair. New console uses internal24000 token scheduling budget; the visible estimated budget is removed, not the server bounds. Max3 samples/4096 final output/cancel/scoring/single diagnostic settlement remain.
- Under a preview-registry mutex, same-owner/same-context repeated Start resolves the same accepted job or fails closed; never creates a second paid run. Accepted preview binding survives until its job is no longer replayable. Missing/expired/unavailable/wrong-node/restart preview cannot dispatch. No stateless signed token can recreate a lost process-local preview/job.
- Existing job registry is still local and not restart durable. Consistent master routing normally provides affinity; without it preview/start/read/cancel may clearly fail. This is deliberate fail-closed behavior, **not** a claim of distributed execution/recovery. Lost job handle never authorizes automatic rerun.
- Explicit selected Key is checked at preview/start and each sample through current allocation projection and existing runChannelTest stable guard after capacity. Removal/revision/scope changes fail, never silently use another Key. Automatic retains current automatic behavior. Same client endpoint intent retained across samples; current capability resolves at dispatch, not a UI assertion.
- Job/probe prompt and output correspond to the same generated samples. Existing channel prompts/overrides may alter the final provider request; do not describe generated prompt as proof no channel injection occurred.

Authorized production is only `controller/channel_fingerprint.go`, `service/channel_fingerprint.go`, `service/channel_fingerprint_job.go`, new focused `service/channel_fingerprint_preview.go`, and one preview-route entry in `router/channel-router.go`. Existing tests: `service/channel_fingerprint_test.go` and `controller/channel_test_request_test.go`. No other channel/relay/model/SDK paths owned. pM owns fingerprint.tsx, fingerprint-api.ts and existing frontend suite. Root owns locales/spec/CI and final acceptance. No shared channel-form writes (pK owns R28).

Required hosted cases: no-paid preview/reshuffle, exact preview-to-wire challenge equality, owner/channel/model/endpoint/count/Key mismatch, expiry/caps, repeated/concurrent Start one run, wrong-process/restart zero dispatch, disabled-health recovery semantics, selected Key reorder/removal/revision/empty scope between samples and after admission, existing output-cap/converted Messages/Responses/cancel/usage regressions. Authenticated route/scoped PAT denial and server owner checks remain mandatory. No test names are claimed as passed.

## R36 proposal handed to p5 (planning only)

1. Separate concepts: client endpoint is the ingress/reply wire format; channel capability is the upstream protocol set/default; per-Key protocol is a dispatch restriction/override for that allocation, not a client allowlist. Messages-only Key must still serve client Chat/Responses where converter supports it. Compaction/Gemini/tool/passthrough constraints are not blanket-convertible.
2. Proposed additive channel settings: ordered `base_urls` HTTP(S) array (independent URL pool, not zipped to Keys) and optional `homepage_url`. Legacy scalar base_url remains the one-element/default compatibility path. Homepage fallback is first configured Base URL, not a random sample or inferred origin. Concrete maximum length/count/validation and sensitive-write classification are p5's contract; do not split arbitrary comma URL syntax or fetch homepage on server.
3. Proposed authoritative allocation field: upstream protocol enum `inherit|messages|chat|responses` (or canonical empty for inherit), default inherit, bumped ConfigRevision on edit, included in projection/cache, copy/reorder/dedup policy and delayed results. Stable allocation ID owns protocol, never map by secret string/index. Schema/migration needs actual three-engine fresh+released upgrade twice.
4. At admitted attempt construction select URL independently once, select eligible stable Key, resolve effective protocol against capability/conversion rules, and retain URL+allocation ID/rev+credential+protocol/config snapshot for that attempt. Do not re-randomize inside adaptor GetRequestURL or between header/body/reply handling. Retry may choose a new URL only as a **new** safely replayable attempt; never replay productive/billable streams or pin-breaking explicit tests. R36 must decide diagnostics' same-URL busy-retry expectation coherently rather than accidentally sampling twice.
5. Precedence: explicit supported per-Key protocol then inherited channel upstream declaration/default, with existing global prefer-Responses only among still-allowed choices; passthrough cannot force a conversion. Preserve channel-specific path/auth and existing override ordering. Native Anthropic mixed Chat/Responses Key support is not proven by merely assigning SupportedEndpoints: adaptor selection/body conversion/header auth/final response routing must be traced together. Explicit per-Key restriction that current adaptor cannot implement rejects before dispatch.
6. URL pool members receive the same configured credential by administrator intent: sensitive-write server permission, safe URL syntax/no userinfo/control characters/fragments, HTTP(S) and existing outbound TLS/proxy/SSRF policy must apply to every member. Do not expose keys, private headers, full plugin settings or extra probes in safe capability metadata. Scheme/host must remain consistent across parsing/dial and redirects; private provider deployments cannot be blanket-broken under the guise of SSRF cleanup.
7. Prefer a bounded selected-channel capability/Key projection for frontend (type, model scope, stable allocation identity/revision, declared/effective upstream protocol and **convertible client endpoints** separately). Do not expand `/options` into a full credential-bearing channel list or require key reveal. Existing get_key_status works as interim metadata but its full per-channel pre-page work is a known cost, not a justification for unbounded all-channel scans.

R36 has no production implementation in this file. p5/root finalize exact schema, resolver precedence and necessary route/source/test ownership separately; R5 fingerprints must not claim the future per-Key protocol setting already exists.

## Official references / security controls

- OWASP Authentication and Session Management Cheat Sheets: keep authenticated server identity/permissions, opaque unpredictable handles, expiry/server-side lifecycle, no credential or usable handle logging, no client authorization substitute. No login/session-cookie mechanism changed.
- OWASP SSRF Prevention Cheat Sheet: validate permitted destination/scheme at connection boundaries, prevent parser/redirect/DNS bypass; pool extends current trusted-admin outbound configuration rather than ordinary-user destinations.
- https://platform.openai.com/docs/api-reference/chat/create — Chat request/reply/stream and optional terminal usage; https://platform.openai.com/docs/api-reference/responses/create — Responses path/envelopes/stream/output cap; https://docs.anthropic.com/en/api/messages — Messages path/content/max_tokens/version/auth. Protocols are not interchangeable endpoints without conversion, and interrupted usage is not evidence permitting replay.

This research is frozen for p5/root handoff; implementation progress/results are reported separately. No R24 draft edits, target migration or production operations are authorized here.
