# Research: Part C risk-control parity and Part D reuse

- Query: inventory every sub2api risk-control setting, default, limit and operation; map it to existing new-api plugins, #107 host review, R10 raw sessions and the shared viewer.
- Scope: internal, read-only source research; writes are limited to this file and `research/r10-root-contract.md`.
- Date: 2026-12-12
- Source state: local sub2api source and current new-api task files; #107 implementation inspected in `E:/MyNewProjects/Temp/new-api-site-model-moderation-20261211`. That worktree is active WIP, not a released API contract.

## Findings

### 1. Current governing boundary

Part D and the session-context addendum now govern the implementation. `prd.md` D4/D5 require one `request_plugin_setting.instances` configuration and existing `relay/common/request_plugin.go` records. Risk control displays plugin status and links to Request processing settings; it must not create an independent reviewer, moderation rule editor, event store or request-content copy. Async is an extra background capability of those same instances. The earlier sub2api inventory below is a parity checklist, not authorization to copy its `content_moderation_config` option or `content_moderation_logs` table.

`design.md` and `implement.md` were updated for C/D in `417b5e514`; the earlier six-tab-only observation is obsolete. The current root decision is eight tabs: Overview, Audit log, Authentication, Sensitive changes, Anomalies, Interception log, Risk control and Settings. D7 retains Settings for the system-wide default-on IP-recording policy and existing audit controls. The accepted R10 v2 coordination decision is recorded in `research/r10-root-contract.md`; it remains a proposal without an implementation SHA.

### 2. Files found

| Path | Purpose |
| --- | --- |
| `D:/My2KProjects/sub2api/backend/internal/service/content_moderation.go` | Configuration, normalization, sync/observe flow, workers, metrics, account penalties and retention. |
| `.../service/content_moderation_engines.go` | OpenAI/TypeSafe profiles and per-engine credential updates. |
| `.../service/content_moderation_typesafe.go` | Thirteen independent TypeSafe questions, score results and skipped-image metadata. |
| `.../service/content_moderation_input.go` | Last-user extraction for supported protocols and reminder/media handling. |
| `.../service/content_moderation_keyword_matcher.go` | Cached case-insensitive multi-keyword matcher; preserves configured keyword precedence. |
| `.../service/content_moderation_redact.go` | URL/credential-like string redaction for retained excerpts. |
| `.../service/content_moderation_email.go` | Hit/ban/cyber-policy email bodies. |
| `.../handler/admin/content_moderation_handler.go` | Config/status/test/logs/unban/hash endpoints and filter/date parsing. |
| `.../repository/content_moderation_repo.go` | Separate sub2api event table, list filters, violation-window count and hit/non-hit cleanup. Do not port its storage. |
| `.../repository/content_moderation_hash_cache.go` | Redis flagged-hash set, single deletion, clear-all and count. |
| `D:/My2KProjects/sub2api/frontend/src/views/admin/RiskControlView.vue` | Complete UI, configuration dialog, engine switching, runtime cards, log detail and actions. |
| `D:/My2KProjects/sub2api/frontend/src/api/admin/riskControl.ts` | Public config/status/key-test/log DTOs and routes. |
| `setting/request_plugin_setting/config.go:13` | Existing new-api authoritative instance option and placement scope. |
| `plugins/tasks/request-filter/plugin.js:1` | Existing keyword/regex rules, configured message, reply checking; #107 adds site-model review. |
| `plugins/tasks/content-moderation/plugin.js:17` | Existing OpenAI moderation plugin, model/category/image/reply configuration. |
| `plugins/tasks/request-redact/plugin.js:5` | Existing PII/credential masking rules and final check. |
| `relay/common/request_plugin.go:16` | Existing findings/step/record types; bounded, no request-content storage. |
| `web/src/features/usage-logs/components/dialogs/request-content-section.tsx:58` | Existing raw-request viewer to extend for D3. |
| `web/src/features/usage-logs/components/dialogs/details-dialog.tsx:1574` | Existing usage-log details invocation that must keep working. |
| `web/src/features/usage-logs/lib/request-content.ts:93` | Existing protocol field/message normalization for the viewer. |
| `common/system_monitor.go:24` | Shared CPU measurement and valid/stale-sample contract. |

`...` in sub2api paths means `D:/My2KProjects/sub2api/backend/internal`.

### 3. Exhaustive sub2api configuration inventory

Sources: `content_moderation.go:143` config, `:276` update input, `:2140` defaults, `:2195` normalization, `:1696` validation; engine profiles `content_moderation_engines.go:15,65`. UI defaults: `RiskControlView.vue:1259`; UI numeric controls at `:428,826,890,919,1054`.

| Key | sub2api default / semantics | Server bound and UI bound |
| --- | --- | --- |
| `engine` | `openai`; alternatives `openai`, `typesafe` | Reject unknown engine. |
| `engine_configs` (update/view) | Independent engine profiles; switch preserves inactive profile/draft | Each profile has `base_url`, `model`, `proxy_id`, `api_keys`, `timeout_ms`, `retry_count`, `thresholds`; update also supports key append/replace/delete/clear controls. |
| `typesafe` (persisted profile) | Absent profile derives TypeSafe defaults | Alternate profile is stored inside the same sub2api config object. Do not introduce another new-api config store. |
| `enabled` | `false` | Boolean. |
| `mode` | `pre_block` | `off`, `observe`, `pre_block`; invalid rejected. |
| `base_url` | OpenAI `https://api.openai.com`; TypeSafe `https://api.typesafe.ai` | Trim trailing slash; empty resets engine default; request-URI validation. |
| `model` | OpenAI `omni-moderation-latest`; TypeSafe `jev-latest` | Trim; empty resets engine default. |
| `proxy_id` | `null` = direct | Update absent/null preserves; <=0 clears; >0 must reference existing proxy. Key test absent uses saved proxy, <=0 forces direct. |
| `api_key` | Empty legacy single-key input | Nonempty key is merged into key list and legacy field cleared. |
| `api_keys` | Empty list | Trim, exact dedup, drop blanks; per-engine pools. No explicit count cap found in normalization. |
| `api_keys_mode` (update) | `append` | `append`/`replace`; append preserves existing keys, replace replaces list. UI forbids empty replace and offers explicit clear. |
| `delete_api_key_hashes` (update) | No deletions | Hash-addressed deletions apply in append mode; key hashes are engine-scoped. |
| `clear_api_key` (update) | `false` | Clears pool; takes precedence over additions. |
| `timeout_ms` | 3000 | <=0 resets 3000; maximum 30000; UI 500..30000. |
| `sample_rate` | 100 percent | Clamp 0..100; deterministic SHA-256 bucket, not RNG. |
| `all_groups` | `true` | Boolean. |
| `group_ids` | `[]` | Positive deduped/sorted IDs, existing groups checked. If all_groups=false and no matching group, skip. |
| `record_non_hits` | `false` | Hits always retained; clean/error rows retained only when enabled in source. |
| `thresholds` | Thirteen values in table below | Known categories merged into defaults, values clamped 0..1; UI percent 0..100, payload divided by100. |
| `worker_count` | 4 | <=0 resets4, maximum32; UI1..32. Source starts32 goroutines and parks IDs outside effective count. |
| `queue_size` | 32768 | <=0 resets32768, maximum100000; UI100..100000. Physical channel100000, effective admission limit configured separately. |
| `block_status` | 403 | <=0 resets403; effective value must be400..599. |
| `block_message` | `内容审计命中风险规则，请调整输入后重试` | Trim; blank resets default. No additional server length cap found. |
| `email_on_hit` | `true` | Hit notification; newly applied ban also gets disabled-account notification independently. |
| `auto_ban_enabled` | `true` in sub2api | **new-api requirement overrides default to false.** |
| `ban_threshold` | 10 | <=0 resets10; UI1..1000, no corresponding upper clamp found server-side. |
| `violation_window_hours` | 720 (30 days) | <=0 resets720; UI1..8760, no corresponding upper clamp found server-side. |
| `retry_count` | 2 | Clamp0..5; at most retry_count+1 requests. **#107 site review's single upstream dispatch is authoritative, so do not port retries around that host.** |
| `hit_retention_days` | 180 | <=0 resets180, maximum3650; UI1..3650. |
| `non_hit_retention_days` | 3 | <=0 resets3, maximum3; UI1..3. 0 does not mean keep forever in sub2api. |
| `pre_hash_check_enabled` | `false` | Checks flagged hash before sampling and AI call. New session-safety restriction in §8 overrides unrestricted source insertion. |
| `blocked_keywords` | `[]` | <=10000 entries, <=200 runes each; trim, case-insensitive dedup, preserve order; matcher case-insensitive. |
| `keyword_blocking_mode` | `keyword_and_api` | `keyword_only`, `keyword_and_api`, `api_only`; invalid normalizes to default. Source keyword_and_api means keyword hard-block OR later API check, unlike new #107 keyword-hit THEN model review. |
| `model_filter` | `{type:all,models:[]}` | `all`/`include`/`exclude`; <=1000 names, <=200 runes, trim/case-insensitive dedup/exact match; include/exclude requires >=1. |
| `cyber_policy_exclude_from_ban_count` | `false` | Exclude both current and historical cyber_policy penalties when true. Handler forwarding is explicitly covered by source regression. |

Adjacent global gates in `service/domain_constants.go:236`: `risk_control_enabled` must be string true before source runs; `content_moderation_config` is source JSON option; `cyber_policy_user_allowlist` is trusted user ID list with log-only behavior. D4 replaces these source configuration concepts with existing plugin enable/scope/config semantics; do not create these option keys in new-api.

Default thresholds (`content_moderation.go:116`):

| Category | Score | Category | Score |
| --- | --- | --- | --- |
| harassment | .98 | harassment/threatening | .90 |
| hate | .65 | hate/threatening | .65 |
| illicit | .95 | illicit/violent | .95 |
| self-harm | .65 | self-harm/intent | .85 |
| self-harm/instructions | .65 | sexual | .65 |
| sexual/minors | .65 | violence | .95 |
| violence/graphic | .95 | | |

### 4. Sync, worker and key behavior that parity tests must capture

- `content_moderation.go:824` source check order: feature gate / config / mode / group / model; pre_block local keyword check; extract content; pre-hash; deterministic sample; available keys; observe enqueue or sync call. A missing config/key/API error **allows** in source. #107 failure policy defaults reject, so keep #107 policy; do not port source fail-open behavior.
- `:939` source keyword_only blocks a keyword hit without AI and allows a miss; api_only skips keywords; keyword_and_api blocks a keyword immediately and checks nonmatches with API. This is not #107's second-opinion algorithm. Reuse the existing request-filter instance and its approved #107 trigger/text/failure policy.
- `content_moderation_input.go:30` extracts the latest applicable user turn from Anthropic, OpenAI Chat/Responses, Gemini and image prompt; TypeSafe SystemOne handles its state/questions specially. Maximum normalized text12000 runes and one image (`content_moderation.go:61,85`). The new async session task must use R10 context assembly instead of copying this last-message extractor.
- `content_moderation.go:1190,1218` bounded nonblocking enqueue; full queue increments dropped count. Sync verdict persistence/penalties are queued too, so log/notification work stays off sync latency in source. `:1256` workers reload current enable/scope/config, track active/processed/errors/queue delay, recover panic. **No CPU gate, session cursor, durable dedup or raw-log scanning exists here.**
- `:1733` source rotates usable API keys for each retry; HTTP400 stops retry; backoff100ms*(attempt+1). `:2431` key freeze:401/403 ten minutes;429/529 one minute; other HTTP errors ten seconds; transport status0 and400 no freeze. These are source capability observations, not permission to add retries outside #107.
- `content_moderation_typesafe.go:12` sends13 independent risk questions and returns category scores; images are counted as skipped, never claimed reviewed. OpenAI uses `/v1/moderations`; TypeSafe uses its own evaluate protocol. Existing new-api content-moderation only implements OpenAI-compatible results; #107 chat verdict is a different closed cyber taxonomy. Preserve explicit engine/model provenance and avoid fabricating score equivalence.
- Runtime config cache TTL1s, refresh timeout5s (`content_moderation.go:99`); request-time snapshot avoids repeated config/keyword construction. New implementation should reuse immutable plugin instance snapshot/publication.

### 5. UI, key tests, list, details and operator actions

`RiskControlView.vue:8` provides manual refresh and settings dialog, active-engine label and unavailable-engine state. Status auto-refreshes every15s (`:2459`). Settings tabs: basic, scope, runtime, response, riskThresholds, keywords, retention (`:1361`). New Risk control tab must show existing instances' status and link to their existing settings instead of duplicating this dialog (D4).

Runtime payload (`content_moderation.go:448`; API `riskControl.ts:144`) contains enabled/risk_control_enabled/mode/engine, effective/max/active/idle workers, queue size/length/usage, enqueued/dropped/processed/errors; sync active/checked/allowed/blocked/errors/average latency; key active/available/total calls and per-key load; flagged-hash count; cleanup timestamp/hit and non-hit deleted counts. Per-key status includes masked/hash identity, unknown/ok/error/frozen, failure/success counts, checked/frozen times, last latency/HTTP status/tested/configured. Per-key load includes active/total/success/errors/average+last latency/last status. CPU pause and session cursor progress are new required status dimensions absent in sub2api.

Key-test UI supports saved or unsaved per-engine keys/baseURL/model/proxy/timeout/thresholds plus prompt and one image; response contains key statuses and audit result flagged/highest category/highest score/composite score/scores/thresholds plus engine metadata and image count. Input image max8MiB decoded/12MiB data URL (`content_moderation.go:85`); do not send credentials to JS or add an unbilled external test path around #107.

List (`RiskControlView.vue:270`; handler `:176`; repo `:266`) supports result, group, endpoint, search, from/to, server pagination default20/max100, newest `created_at,id` first. Result presets hit/flagged, blocked/block, pass/allow and error. Search source covers request_id, user_email, key name, model and excerpt. Date supports RFC3339 or YYYY-MM-DD; end-date includes the whole day. Current task adds explicit user/category/model/source/session filters.

Rows display time, group, user/email/id, credential name, endpoint/provider/model, result, highest risk score/category/matched keyword, rolling violation count, email/auto-ban flags, latency and queue delay. Detail modal shows source engine/model/rules version/skipped images, scores versus thresholds, error and bounded redacted input excerpt. In new-api keep plugin metadata/identities in the existing format and resolve original input from shared raw viewer; do not copy even an excerpt into a second request-content store.

Source operations (`riskControl.ts:264` onward): GET/PUT config; GET status/logs; POST api-keys/test; POST users/:id/unban; DELETE hashes with body input_hash; DELETE hashes/all. Source UI only exposes single known-hash deletion and clear-all/count, not a paginated hash inventory. C4's list view is additional. Existing endpoints must be checked for extension per D6 before any new endpoint is proposed. New unban/hash mutations require root + action-bound single-use proof + durable audit, even though source UI only confirms clear-all.

### 6. Violation count, bans, notifications, hash and cleanup semantics

- `content_moderation.go:1970` current hit contributes1 plus previous flagged events within window. Admin users are exempt from auto-disable. Status change invalidates auth caches. Hit email follows email_on_hit; newly applied disable sends disabled-account email too. Log records violation_count/auto_banned/email_sent. Source has count, **not a graded suspicion score or configurable weights**; score treatment for suspected versus confirmed findings is a new contract to freeze.
- `repository/content_moderation_repo.go:195` count excludes hash_block, cyber_log_only and risk_control_log_only, optionally excludes cyber_policy, and starts strictly after the most recent auto-ban to avoid immediate rebans after unban. Preserve intended semantics explicitly; duplicate delivery must not increase score/ban twice.
- `content_moderation.go:1348` unban is idempotent status active + auth-cache invalidation. New task must audit and reauthenticate it, protect root/admin authorization, and define how score window/baseline behaves after unban.
- `content_moderation.go:374` source content hash is SHA-256 over normalized text with text prefix plus ordered image digests. `repository/content_moderation_hash_cache.go:11` keeps a Redis set, with no TTL; hash precheck before sampling avoids AI and source hash_block neither adds violation penalty nor re-adds hash. Source hash lookup error allows; task policy must be explicit through existing plugins.
- `content_moderation.go:1946` source stores hashes for every model-flagged input. **Do not port this unrestricted rule:** task session addendum forbids global poisoning by contextual benign strings such as continue; see §8.
- `content_moderation.go:1484` cleanup starts after5min, then24h interval, bounded30min; separate strict older-than hit/nonhit cutoffs. Source separate log table cleanup cannot be copied onto the mixed HMAC audit table as arbitrary row deletion. p15/p16 chain-retention primitive and existing log/plugin record lifecycle must be respected, and global hash lifetime must be defined independently of event retention.
- `content_moderation.go:1910` excerpts are redacted and240 runes; raw errors remain a source field. New implementation must retain fixed safe failure classes, never raw provider errors, credentials or request content in plugin/audit metadata.

### 7. Reuse map and #107 shared host dependency

| Capability | Reuse | Gap / required coordination |
| --- | --- | --- |
| Enable/group/model scope | `setting/request_plugin_setting/config.go:13,28` existing Instance.Enabled/Global/Groups/Models/PluginScope | Use existing instance identity; no mirrored risk-control config. Exclude-only source scope has no direct instance equivalent; extend existing placement contract if still needed. |
| Keywords/regex/local block/message | `plugins/tasks/request-filter/plugin.js:1` | Existing keyword preset and #107 second opinion; do not import source standalone keyword service. |
| Moderation categories/images/model | `plugins/tasks/content-moderation/plugin.js:17` | Source thresholds, TypeSafe profile, key pool/proxy/retry UI exceed current plugin schema; changes belong in that module/config contract and need ownership with Request processing. |
| Masking | `plugins/tasks/request-redact/plugin.js:5` and safe log projections | Reuse categories/rules; never enable/alter users' existing relay masking just to sanitize stored viewer data. |
| Chat review | #107 `pkg/jsplugin/review.go:26,38`, `relay/requestplugin/review.go:21`, `controller/site_review.go:61` | Background caller must use pY/p0's extracted shared host, not invoke unexported relay callback or bypass plan gates. |
| Interception findings | Administrator `RequestPluginStep` at `relay/common/request_plugin.go:26`; private projection at `service/log_info_generate.go:93` | Extend the admin Step with review/session/turn/coverage metadata and persist async results through the existing audit outbox. Do not place private review metadata in public `RequestPluginRecord` (`:54`), capped at `:138,145`. |
| Ban/unban/config evidence | Existing user status/session revocation/cache invalidation + audit durable outbox | Cross-store side effects require idempotency; raw content belongs only in R10 store. |
| Raw data/session binding | `12-08-long-context-cpu` R10, PRD lines45-59; owner `wAC:p1A`, implementing Pi `wAC:p1E` | Request reconstruction/session lookup/message hash/turn cursor API remains for p1A/p1E to freeze; do not build alternative hashes or sessions. pY/p0 owns #107 review host only. |
| CPU source | `common.GetSystemStatus():168`, `SystemStatus.CPUValid():48` | Read real valid fresh usage, not CPUOverloaded's three-consecutive relay admission guard; do not treat missing/stale/disabled monitor as idle. |

#107 frozen design keys (`12-10-site-model-moderation/design.md:31`): reviewEnabled=false, reviewModel=deepseek-v4.1-flash, reviewApiKey write-only, reviewEndpoint=/v1/chat/completions, reviewTimeoutSeconds=5 in1..15, reviewFailurePolicy=reject, reviewInvalidVerdictPolicy=reject, reviewTrigger=user_text/all_checked (default user_text), reviewText=last_user/all_user/all_checked (default last_user), reviewPrompt. Existing `request_plugin_setting.instances` is sole option. Credentials are saved as `_review_secret`, purpose `options/request_plugin_setting.instances/reviewApiKey/<instanceID>` (`#107/setting/request_plugin_setting/review.go:10`); API/JS strip it; empty edit preserves, explicit clear removes. Proof scope is `request_plugin.review.update` (`#107/service/security_verification.go:24`).

#107 WIP request contract: endpoint/model/systemPrompt/text/maxTokens32/temperature0/timeoutMs; result verdict/category/failure (`pkg/jsplugin/review.go:26,38`). Closed categories are malware/exploitation/intrusion/credential_theft/ddos/jailbreak/other_cyber_abuse; allowed requires none. This is not a probability vector for sub2api's13 categories; no fabricated thresholds or confidence. Preserve general-chat prompt hardening and strict parser. WIP bounds text128KiB, policy16KiB, verdict4KiB (`:18`); fresh random delimiters and fixed secret-free failure classes (`controller/site_review.go:65`).

The WIP host registration `SetReviewRelayFunc` exposes registration, while actual guarded call is private `Plan.reviewModel` (`relay/requestplugin/review.go:84`). That path owns encrypted credential access, complete config+text+instance+origin-user digest, request-local reuse,10min verdict cache,30 actual calls/origin-user/min rolling window and fixed failures. Calling registered relay function directly would skip these controls. Parent reports p0 is extracting the public shared host; wait on that concrete API for implementation and preserve its controls. One logical #107 review has at most one upstream dispatch, normal review-key authentication/eligibility/billing, server-only recursion skip, bounded deadline and no user-controlled bypass.

### 8. Part D / session implementation acceptance map

1. **Priority:** unify existing views/modules first. Old `/usage-logs/audit` becomes a link into the center per D1; ordinary usage-log detail/raw behavior remains. Current root decision: eight tabs including Settings for D7; the earlier seven-view list omitted that retained tab.
2. **One viewer:** extend `request-content-section.tsx` rather than create an audit-specific payload dialog. Existing viewer fetches by ref, gcTime0/retryfalse/no window-refetch, displays protocol fields/messages and CopyButton. It currently eagerly stringify-pretty-prints whole payload and renders every message (`:85,113,208`), lacks tree/raw tabs/search/session/virtualization. D3 needs structured summary, collapsible wrapped role messages, per-message/full copy, search, JSON tree/raw switch, virtualized multi-MB content, phone/themes,2.5MiB real-backend Playwright. Check CodeBlock/CopyButton/Collapsible/JsonCodeEditor candidates before new UI.
3. **R10 ownership:** `wAC:p1A` and its Pi `wAC:p1E` own session binding, message hashes and the cursor/reconstruction API. Use their session_id/user_id/token_id/turn/request_id and shared canonical message hashes. Explicit session identifier first, otherwise longest common message prefix for same user+token. R10's single byte pass supplies hashes to both R9 and raw logging; no second parse/hash pipeline. Current main `model/common *request*` files did not expose the new session reconstruction API at research time.
4. **Cursor:** root accepts the primary `RequestSessionReviewCursor` metadata table, keyed by consumer instance/policy revision plus authorized tenant/session identity. It contains IDs/hashes/lease/cursor only, no events/content/secrets/summaries. Use unique per-attempt claim token, DB-time TTL60s/renewal20s and primary transaction fencing before durable result enqueue plus cursor commit. This supersedes the Option-cursor alternative in §10. R10 owner p1A/p1E freezes read/progress APIs; p1E does not write findings.
5. **Budget:** root v2 proposal uses worker explicit context8 and Text96KiB, always under guarded host max128KiB. New messages take priority, then bounded recent user/assistant and tool/media previews; report exact coverage. HTTP context0/max50 is a separate read policy. Do not forward600k–850k tokens or claim omitted content reviewed. No new summary store is accepted; reuse an existing R10 summary only if its owner supplies it.
6. **CPU:** stop dispatching new work immediately on a valid above-threshold sample and cancel/pause in-flight review work according to the agreed host contract. Existing monitor updates every5s and relay CPUOverloaded requires3 samples (`system_monitor.go:76`); reusing that boolean would delay this task's pause. Deterministic injected CPU/clock/cancellation tests must cover high, resumed-low, stale/missing sample and restart. Keep relay hot path free of scan/AI/queue waits.
7. **Hash safety:** only self-contained confirmed violations above an agreed minimum length or root-confirmed messages enter global synchronous pre-hash. Contextual/multi-turn hits remain session/turn evidence and suspicion only; benign continue/acknowledgment never becomes a global block. Reuse R10 message identity and distinguish policy/config version, not an unrelated truncated last-user digest. Test same message in benign/abusive contexts and deletion/clear propagation across instances.
8. **Evidence:** extend administrator `RequestPluginStep`, not public `RequestPluginRecord`. Existing audit outbox carries per-turn Step review metadata: operation_id/source/session_id/turn_seq/message_indices/verdict/category/suspicion_delta/self_contained/coverage, with string event_id/request_id. No raw content, credentials or model prose. Resolve target user/token from the authorized audit target or surviving log link, not invariably the root actor; target0 fails. Interception categories remain keyword-blocked, sync AI-rejected, pre-hash blocked, async flagged, auto-banned and review error.

### 9. Root contract alternatives — proposals, not delivered behavior

- **C3:** retain #107's closed verdict/category without presenting it as probability or confidence. Keep an explicit suspicion score separate from confirmed-violation count. A suspected/contextual finding may raise the suspicion signal under a root-frozen rule; only confirmed violations count toward the configured ban threshold/window. Do not infer that a binary model verdict provides a calibrated numeric score. Preserve auto-ban=false default and idempotent event identity. Exact weights/confirmation handling remain root-owned choices.
- **C4:** root-confirmed hash admission takes precedence; automatic admission additionally needs a self-contained-violation classification and minimum length gate. Contextual findings bind only to their R10 session/turn and suspicion. No global benign short-message block, and no assumed numeric length before root freezes it.
- **C6:** expiry of query projections/coordination metadata must not delete an interior HMAC audit row. Keep audit evidence under core's chain-safe retention contract; expire separate metadata/references using the existing owning lifecycle. A non-hit UI retention setting is not permission to rewrite or re-sign audit history.

### 10. Historical coordinator alternatives — rejected as cursor storage

The prior internal Option-cursor proposal and SystemTask-history alternative are **rejected by root**. They are retained here only as the D6 reuse evaluation. The accepted replacement is primary `RequestSessionReviewCursor` coordination metadata, with no second event or content store; see `research/r10-root-contract.md`. Existing SystemTask scheduling/heartbeat patterns can inform execution but do not own durable per-session completion.

**Observed reusable mechanisms:**

| Existing code | Evidence and implication |
| --- | --- |
| `model/system_task.go:46` SystemTask | Existing Payload/State/Result JSON text, ActiveKey uniqueness, task identity and primary DB lifecycle; suitable for a scheduler run's bounded operational progress, not raw messages or findings. |
| `model/system_task.go:112` CreateSystemTask | Creates one active row per type via ActiveKey=type. Two concurrent schedulers can deduplicate creation; do not create one registered dynamic type per session. |
| `service/system_task.go:32,40,58` | SystemTaskHandler/ScheduledSystemTaskHandler + RegisterSystemTaskHandler already provide background integration. Run must honor ctx and finish the task. |
| `service/system_task.go:303,327,365` | EnqueueSystemTask, claim pass and periodic scheduler exist; one claimed handler per type, each dispatched separately. One review-coordinator type can host a bounded worker pool and queue without adding a scheduler subsystem. |
| `model/system_task.go:375,418` | ClaimSystemTask + acquireSystemTaskLock use one existing per-type lock row with expiry and owner/task identities. This lease is on primary DB, independent of LOG_DB. |
| `service/system_task.go:22,410` | Lock TTL60s, heartbeat20s; runWithLeaseHeartbeat cancels handler context on renewal loss. Reuse cancellation; add a child CPU cancellation boundary without modifying unrelated relay thresholds. |
| `model/system_task.go:473` | UpdateSystemTaskStateWithContext fences writes by running status, owner and live lease; handles MySQL no-op affected-row behavior. Reuse for current run progress. |
| `model/system_task.go:574,580` | FinishSystemTaskWithContext fences terminal writes then releases only the owning lease. A cancellation does not manufacture ownership. |
| `model/system_task.go:246,342` | Both task-history cleanup paths preserve only the latest row per type. Therefore historical task JSON alone cannot retain all session cursors. |
| `model/option.go:25,430` | Rejected cursor storage: Option is configuration and checked writes publish settings/bump sync; cursor churn must not become configuration publication. |
| `controller/option.go:84,96` and `model/option.go:233,723` | Rejected cursor storage: generic settings read/load/mutation boundaries expose or publish ordinary keys; an internal name alone does not protect cursor metadata. |
| `model/system_sync_task.go:65`; `model/system_task.go:38,419` | Existing permanent options sync anchor is expressly not a task lease; never repurpose/renew it as the C2 coordinator lease. |

**Rejected placement summary:** audit_logs is event storage and must not be a mutable cursor; public RequestPluginRecord is public and capped; Option is configuration publication; SystemTask history cleanup preserves only the latest row per type. The dedicated primary cursor metadata table resolves these concrete extension gaps. Scheduler reuse is distinct from cursor persistence. No Option namespace/cursor writer or task-history cursor snapshot should be implemented from this historical section.

### 11. Related specs and external references

- `.trellis/workflow.md`: research persistence and subagent scope. No `research.jsonl` exists for this task; injected research context plus PRD/design/implement used; no implementation/check manifests loaded.
- `.trellis/spec/backend/logging-guidelines.md`: raw payload only in LOG_DB detail storage, exact surviving user/request/ref authorization, bounded decode, retention fences, existing compact monitor does not hold identity/content.
- `.trellis/spec/backend/database-guidelines.md`: SQLite/MySQL/PostgreSQL real instances, additive upgrade/restart and index preservation.
- `.trellis/spec/backend/secure-verification.md`: proof single use/action/session binding, durable audit before proof delivery, no401 credential replay.
- `.trellis/tasks/12-10-site-model-moderation/design.md`: same host/secret/config/parser/billing/no-recursion and single upstream attempt.
- `.trellis/tasks/12-08-long-context-cpu/prd.md:45`: complete content-addressed raw store, session identity, shared hashes and lazy retention GC.
- No external documentation or live provider calls used: this is a local source parity inventory, not a model-policy equivalence or passing-test claim.

## Caveats / Not Found

- pY/p0's #107 public shared-host contract and p1A/p1E's R10 session cursor/reconstruction contracts are still dependencies; WIP symbol observations above must be rechecked against their delivered commits. Do not call private relay functions or copy guards to ship early.
- Source parity options include two score-based external engines, while approved #107 is a billed site chat reviewer with a closed cyber verdict. Part D requires existing modules/config; extend the proper existing plugin for missing features, and have parent reconcile exact score/engine/timeout/retry semantics before advertising parity.
- Suspicion weights and minimum self-contained hash length remain root-owned numeric choices. Reviewer budget is now the root v2 proposal: worker explicit8 context turns and96KiB Text under host128KiB; no new summary store. All v2 decisions are design, not an implementation/pass claim.
- Selective hit/nonhit retention over mixed HMAC audit rows can create interior gaps; source's separate-table deletion cannot be transplanted. Coordinate record location/cleanup semantics with core/API owners while preserving single storage and tamper evidence.
- No source CPU pause, session-aware cursor or deduplicated raw-log sweep exists in sub2api's content moderation workers. Those are additional new-api requirements and need their own failure/restart/concurrency tests.
- No build, test, formatter, dependency installation, product script, database command or Git operation was run locally.
