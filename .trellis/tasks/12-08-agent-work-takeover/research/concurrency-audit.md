# R42 + R36 concurrency audit — independent reviewer p5

## Conclusion and evidence boundary

**NOT ACCEPTED. The inspected R36 worktree still contains the production drain-gate failure and additional capacity lifecycle defects.**

- Reviewer: fresh Pi session `01a26589-68e9-747d-9b4e-331755c82953`, `wAC:p5`; coordinator/report recipient `wAC:pJ`; implementation owner `wAC:p4`.
- Active approved task: `E:/MyNewProjects/My2KProjects/new-api/.trellis/tasks/12-08-agent-work-takeover`.
- Inspected tree: `E:/MyNewProjects/Temp/new-api-key-concurrency-groups-20261211`, HEAD `8a72f842d0dfe8586f77746ea7374062168036e7` **plus live uncommitted R36 changes**, observed 2026-12-11 23:14 +08:00. References below describe that snapshot, not an implementation SHA that has not been produced.
- Mandatory destination after root imports this report: `.trellis/tasks/12-08-agent-work-takeover/research/concurrency-audit.md`.
- Read global/repository/frontend AGENTS, pi-rules, current main PRD in full (R36/R42/R43/R44 including audit-first and two-process requirements), billing.md in full, historical capacity design, relevant specs and prior review evidence. Complete central capacity/policy/pool/wait/management implementations and call chains listed below were read. Reading and final-head comparison continue; unlisted provider implementations and some full test files are not claimed reviewed.
- No implementation/test source, repository state or Git refs changed. No local build, tests, install, formatter, database or browser executed. Required executable proof is owned by p4/root in Actions. Static counterexamples below are not represented as executed tests.
- Production evidence supplied by root: #67 drain gate, dead active boot rows, UI 0/10; backups `/root/ccp-backup-20261211.csv` and `/root/ccpol-backup-20261211.csv`. This reviewer did not change/probe production.

## Required invariants

| ID | Contract |
|---|---|
| I1 | Admission is an atomic decision from the same shared Redis TTL lease set(s) counted by the console. No SQL pending/participant, local owner counter, local waiter or local policy flag decides admission. |
| I2 | Every selected Key resolves to exactly one stable pool: channel default, its own explicit policy (0 remains unlimited), or named group. Group membership overrides but does not erase the saved fallback policy. Revision/name/credential text is not a capacity identity. |
| I3 | A committed limit/membership change governs new admissions immediately on both nodes. In-flight attempts retain their admitted ownership and finish. Neither new generations nor edits reset counts; no peer-drain acknowledgement is required. |
| I4 | Stopped renewal, kill, restart, deploy and lost Redis state leave no permanent blocker; dead ownership/wait/marker evidence expires within one 30-second TTL. Expiry decisions use Redis TIME, not gateway wall clocks. |
| I5 | Finite enforcement never degrades to per-process admission. `CHANNEL_CAPACITY_ENFORCEMENT=off` bypasses all capacity/queue/policy enforcement and cancellation, while preserving counting-only telemetry where available. |
| I6 | Release is owner-specific and idempotent, after actual provider/body/socket cleanup on every exit. Loss of finite ownership cancels that provider work, including preprocessing and nonstandard transports. No old release/renewal revives or removes a successor. |
| I7 | A local refusal records atomic live count/limit for saturation or a bounded Redis failure category for unavailable; channel testing returns that cause immediately, not a 300-second wait. |
| I8 | Custom model Key route order precedes channel priority; only unlisted eligible candidates are appended by priority. Capacity traversal does not consume the upstream retry budget or bypass pins/strict affinity. |

## Confirmed bugs — report as failing tests before fixes

All were sent immediately to `wAC:pJ` and, under the explicit audit-first instruction, `wAC:p4`. They remain **OPEN in this inspected snapshot**.

### A1 — dead DB participant permanently blocks admission (P0)

`service/channel_capacity_policy.go:52-61`, `model/channel_capacity_policy.go:131-180`, `model/channel_key_entry.go:647`.

Trigger: admit on process A, leave its participant `active=true`, kill A, then change channel limit/Key policy/group membership. Even after every Redis lease expires and display reads 0, `pending_fingerprint` clears only when all SQL active rows are zero. `beginChannelPoolPolicy` returns saturated before Redis. It also freezes unaffected independent pools in the channel. Violates I1/I3/I4/I7 and reproduces the supplied incident. No administrative boot retirement or manual DB edit is an acceptable recovery prerequisite.

### A2 — durable Redis recorded count reinstates the drain deadlock after TTL (P0)

`service/channel_key_capacity.go:34-74`, `service/channel_key_wait.go:341-357`.

Trigger: finite default/private/group pool has one owner; owner dies without Release. ZSET/member expires, but the control HASH has a nonexpiring positive `:count`. Acquire returns -2 for missing set, removed expired member or mismatch with recorded count; Go installs SQL drain. Redis restart with another SQL peer active also rejects initialization. Removing only A1 does not repair this second gate. Violates I1/I4. Stale `generation`/`retired:<boot>` control fields are also persistent admission inputs, not TTL leases.

### A3 — dead queue ticket blocks empty capacity for 300–3600 seconds (P1)

`service/channel_wait.go:141-148,266,787-815`; `service/channel_capacity.go:202-219`; `service/channel_key_capacity.go:66-74`.

Trigger: A registers a waiter with the default five-minute request deadline, then dies. Another process sees a live queue head until that full deadline, so immediate admission returns saturated even with live leases 0 and an available limit. The ticket is not renewed with a 30-second liveness TTL. A queue max-request deadline is not a process liveness deadline. Violates I1/I4/I7. Global/user queue limits likewise retain dead tickets until the long deadline.

### A4 — diagnostic acquisition waits instead of returning the refusal (P1)

`service/channel_diagnostic_capacity.go:47,117-138`; `controller/channel-test.go:313-318,370-379`.

Trigger: test a finite full pool, or a pool blocked by A1. `AcquireAllocation` immediately calls `WaitAllocation`; the request parks rather than showing saturated/unavailable live evidence. Explicit after-upstream-busy retry uses WaitAllocation too. Violates I7. Single test, all-test/automatic tests and fingerprint share this path; all require explicit behavior checks rather than silently preserving this old waiting contract.

### A5 — Redis disabled falls back to node-local enforcement (P1)

`service/channel_capacity.go:671-688`; `service/channel_key_capacity.go:191-219`; `service/channel_wait.go:115-117,375-445`.

Trigger: two gateways use a finite limit N without the shared coordinator. Each local map admits N, so deployment total is 2N. Local waiter/policy state also refuses a request independently of Redis. This was explicitly supported by the old design but is superseded by the latest multi-node rule. Violates I1/I5. The rewrite must not reinterpret a configured Redis outage as permission for this branch.

### A6 — no counting-only emergency switch (P1)

Admission/queue/pool code contains no `CHANNEL_CAPACITY_ENFORCEMENT` reader or branch in this snapshot. Setting the required environment variable therefore leaves finite rejection, SQL gates and lease-loss cancellation intact. Violates I5; reproduce using saturated pools, dead SQL rows, a Redis outage and waiting paths, not just an unlimited happy path.

### A7 — local refusal evidence is missing from the actual selected-pool path (P1)

`service/channel_key_capacity.go:234-247`, `service/channel_capacity.go:621-630,1065-1066,1219-1248`, `service/request_policy.go:27-39`.

Trigger: selected allocation pool is saturated or its Lua command fails. Saturation returns only a generic error; no atomic live count accompanies it. Pool Redis failures discard the underlying error category without invoking the existing safe Redis logger. Policy events retain only error code/source. Existing diagnostics tests predominantly exercise the legacy channel API, not the selected pool. Violates I7 and prevents the required post-deploy below-limit saturation check.

### A8 — pure concurrency/group edits terminate in-flight WebSockets (P1)

`controller/channel_concurrency_groups.go:183`; `controller/channel_key_allocations.go:750-752`; `controller/channel.go:96-97`; `service/ws_close.go:11-12`; `pkg/wsmanager/wsmanager.go:108-113`.

Trigger: create a group, rename a group, change its limit/assignment, or save per-Key concurrency while an unrelated realtime/Responses connection is generating. The handler closes all channel sockets and broadcasts that close to the other nodes using reason “channel disabled or deleted.” This is not a disable operation. Violates I3/I6. Preserve security-related disable/revoke close behavior, but test capacity-only mutations with blocked in-flight output and require terminal completion under the old lease.

### A9 — provider-plugin chained paid requests ignore the lease context (P1)

`relay/channel/providerplugin/chain.go:148,168,223`; `relay/channel/api_request.go:750-803`.

Trigger: type-61 `converter: plugin` route (first request or follow-up) reaches an upstream that stalls at headers/body. `sendStep` constructs `http.NewRequest` with Background context; the shared sender does not rebind it to `c.Request.Context()`. Client abort/lease-loss cannot cancel that actual HTTP request or its read. The admitted owner can expire while the upstream operation is still connected; the other node reuses capacity. Violates I4/I6. Ordinary `DoApiRequest` correctly uses NewRequestWithContext; testing only that sender misses this branch.

### A10 — Volcengine TTS WebSocket ignores lease loss and can retain ghost ownership (P1)

`relay/channel/volcengine/tts.go:212,251-254`; `relay/channel/volcengine/adaptor.go:355-387`.

Trigger: real AudioSpeech default Volcengine TTS path sends a request, upstream stops sending but holds its WebSocket. Dial uses Background; receive loop has no lease-context close callback or read deadline. Client cancellation/finite lease loss does not close it, so handler stays blocked and renewal continues after client disconnect, or physical work survives an expired lease. Violates I4/I6. The ordinary realtime helper already closes both sockets on request-context cancellation (`relay/websocket.go:43-49`); that proof does not cover this audio-specific socket.

### A11 — preprocessing uploads ignore cancellation while already holding capacity (P1)

`relay/channel/dify/relay-dify.go:91-103`; `relay/channel/replicate/adaptor.go:486-493`.

Trigger: admitted Dify inline-image chat or Replicate image edit blocks in its upload before the main generation request. Upload uses Background NewRequest/general client. Abort/lease-loss does not end the upload. This can keep a ghost counted request indefinitely or leave out-of-lease upstream traffic after TTL. Violates I4/I6. Treat these as continuations of the same attempt, not as a reason to allocate a second pool slot. No unrelated credential/OAuth/polling limit is requested.

### A12 — channel total is displayed against only the default pool's cap (P1)

`controller/channel_concurrency.go:65-83`; `service/channel_capacity_metrics.go:40-83`; `web/src/features/channels/components/channel-concurrency-context.tsx:144-147`.

Trigger: channel default limit 3 plus an independent Key limit 3 runs six attempts; channel card/details reports 6/3. Two named groups of ten are likewise summed into current while denominator remains channel default. A default pool with no eligible inherited Key also contributes a misleading denominator. Violates I1/I2 and the historical metrics design distinguishing shared pool from effective total. Derive/deduplicate eligible pool capacity, preserve unlimited, or label the default-pool reading with that pool's current; never pair total current with one pool's limit.

## Inventory: acquisition, renewal, release, wait, count and display

### Core ownership mechanisms

| Surface | Obtain / decide | Renew | Release / failure | Count / presentation |
|---|---|---|---|---|
| Legacy/unattributed channel | `service/channel_capacity.go:637-696,1049-1075`; Lua :198-219 | :1116-1196, Redis TIME :277-290 | Release :573-619; owner-specific cleanup :854-908 | Lua :245-258, `channel_capacity_metrics.go:40-125` |
| Selected stable Key/default/group | `channel_capacity.go:652-658,1199-1214` -> `channel_key_capacity.go:152-256` -> local/SQL policy gate | `channel_capacity.go:1132-1147`; pool Lua `channel_key_capacity.go:82-93` | `channel_key_capacity.go:95-109,259-282`; currently release script error ignored; stale recorded count is A2 | Channel total ZSET plus pool ZSET/control hash; I1 is not satisfied by maintaining several disagreeing authoritative counts |
| Unlimited/counting lifecycle | `channel_capacity.go:701-786`, `channel_key_capacity.go:172-188` | :913-1006; current pool telemetry generation can cancel an otherwise unlimited lease | last handle :542-570 -> :802-846; cleanup :854-908 | local lost-owner markers :294-325 + shared incomplete marker :234-242; local evidence can make nodes display different availability |
| Detached native task continuation | `WithChannelCapacityCancellation`, `channel_capacity.go:413-436`; `relay/channel/task/jsplugin/adaptor.go:607-649` | same lease maintenance; no extra admission | response `deadlineBody.Close` :659-670 releases detached handle; outer submission releases owning attempt | one attempt/owner, not one owner per retained handle |
| Durable SQL gate | `channel_capacity_policy.go:38-68`; `model/channel_capacity_policy.go:84-183` | periodic SQL sweep :89-130 | owner release :71-76; shutdown flush :135-169; explicit administrative retirement `controller/channel_key_allocations.go:25-57` | Not a display lease source; A1 is the source-of-truth disagreement |
| FIFO waiter registration | `channel_wait.go:161-223,252-317`; Redis :787-815 | no short liveness renewal | cancellation/grant race :201-220; remove :320-344; cleanup :701-774 | queue heads affect acquire but are absent from the 0/N number (A3) |
| Legacy FIFO grant | `channel_wait.go:556-670`; Lua :825-877 | lease :1116-1196, separate busy probe :907-917 | exact receipt/ticket/owner/probe cleanup :701-774; no replay of admission during cleanup | queued lease's stable Key attribution `channel_capacity.go:461-496` |
| Pool FIFO grant | `channel_key_wait.go:62-158,160-226,228-290`; Lua :313-399 | same pool lease/probe lifecycle | nonselected reservations released :239-256; grant owner transferred :270-288 | current local policy reservation controls SQL initialization; A1/A2/A3 still apply |
| Upstream-busy backoff/probe | `channel_wait.go:451-500`; busy Lua :879-887; pool keys `channel_key_wait.go:27-33` | probe :907-917; `channel_capacity.go:1148-1170` | success :505-526, release :528-553; only exact probe token clears | Generic upstream 429/quota is not a capacity signal; preserve classifier and routing-avoid separation |

### Entry-point and lifetime map

| Path | Admission owner and full downstream chain | Normal/error/abort/timeout/panic cleanup owner | Restart / Redis / two-node review |
|---|---|---|---|
| Chat/completions/moderations, Claude, Gemini text | `router/relay-router.go:112-127,248-250`; `controller/relay.go:231-243,257-271` -> text/Claude/Gemini handlers -> transport | outer `defer lease.Release` protects setup panic; inner deferred release after handler and Reply finish; scanner closes body and joins goroutines `relay/helper/stream_scanner.go:177-195,350-370` | normal Redis scripts TIME based, but selected pools blocked by A1/A2; provider chain A9 and Dify A11 invalidate cancellation proof |
| Responses HTTP / compact | `router/task-plugin-protocol-router.go:29-34`, `relay-router.go:131-134`; same Relay attempt -> `relay/responses_handler.go:50-91` | body/converted-body closer inside handler; Release after DoResponse, including converted stream | keep stream commit gate/retry boundaries; tests must use authoritative allocations, not legacy telemetry |
| Embeddings / Gemini embeddings / rerank | `controller/relay.go:43-46,67-71`; `relay/embedding_handler.go:19-117`, `gemini_handler.go:147-280`, `rerank_handler.go:21-131` | same outer/inner Release; handler/adaptor closes body; no detached generation | all spend one resolved pool; SQL/Redis fault matrix currently not exercised per transport |
| Image generation / edits, passthrough/multipart | `router/task-plugin-protocol-router.go:36-43`; `controller/relay.go:35-37`; `relay/image_handler.go:33-257` | converted reader closed; DoResponse/body cleanup precedes Release; Replicate upload A11 | preserve billing quantity validation; no extra lease for multipart/preprocessing |
| Audio speech/transcription/translation | `relay-router.go:166-176`; `controller/relay.go:38-42`; `relay/audio_handler.go:17-83` | ordinary HTTP handler cleanup -> inner Release; Volcengine TTS socket branch A10 | lease-loss cancellation must reach actual connection, not just request DTO/context |
| Alpha/deepseek tools | `relay-router.go:137-150`; Relay -> `relay/alpha_search_handler.go:21-129`, `deepseek_tools_handler.go:27-159` | explicit body Close inside helpers; same outer release | included in ordinary lease path; don't omit from route audit because no token usage |
| Playground | `router/relay-router.go:78-85`; `controller/playground.go:45-102` -> Relay | no separate lease; same Relay lifecycle and pin | selected hidden/auth behavior unchanged; UI selection must not bypass slot acquisition |
| Realtime `/v1/realtime` | `relay-router.go:102-109`; Relay acquires before upgrading/dialing -> `relay/websocket.go:19-72` | helper defers upstream Close; request context AfterFunc closes client+target; Relay inner Release, outer guard and client close | one lease per upstream connection, not each realtime event; config-only close A8; kill recovered only when A1/A2 removed |
| Responses WebSocket | `controller/responses_websocket.go:131-147`; `relay/responses_websocket.go:447` session-context acquisition | pending lease defer :305-312; dial failure :490-493; transferred to setTarget :1068-1087; shutdown :1140-1165 closes target **then** releases; `runRequest` panic recovery :228-276 | reuse keeps one session lease, per-turn credentials revalidated :837-947; route only retries another channel on capacity; verify independent sibling behavior and final leak counts separately |
| Retrying channel/Key / affinity | `controller/relay.go:545-648`; `middleware/distributor.go:777-828`; `service/channel_select.go:328-422,559-687` | old attempt released :270 before next; failed queued revalidation releases :767,782,795; exact allocation bound after grant | pins and strict bindings are eligibility, not local occupancy authority; route order must survive rewritten traversal |
| Generic/native task submission / openai_video | `router/task-router.go:18`, protocol-router :45-49; `controller/relay.go:1210-1265` -> `relay/relay_task.go:204-451` | outer defer :1239 protects panic; early body error :1245; per-attempt defer :1258-1271; adaptor body Close :395; native SSE detached handle as above | submission exchange only; accepted remote job is not a held capacity slot; locked first-attempt selected allocation needs explicit regression |
| Task Responses bridge | `controller/plugin_protocol.go:278-327` independent bounded submission context -> same executeTaskSubmission | submission cancels its own deadline after durable barrier; lease released there, not held for observing DB | DB-only observation :467+ / :696+ has no generation slot by contract; process death loses only the active submission lease |
| Task Image bridge | `controller/plugin_protocol_image.go:58-88` -> same submission; :194-239 poll | submission lease closes at submission cleanup; request cancellation stops in-request waiting; background task remains durable | task polling intentionally excluded from generation occupancy; do not add a silent policy change |
| Task single/batch polling, user realtime fetch | `service/task_polling.go:373,593`; `relay/relay_task.go:595`; jsplugin adaptor :839-1029 | response body defers at task_polling :378/:597 and relay_task :599; no capacity lease acquired | **intentional generation-slot exclusion** in old design §4. The earlier message calling this absence an overlimit bug was withdrawn immediately on reading that explicit contract. Fetch interfaces lack caller context; record separately, not a capacity finding |
| Legacy Midjourney / SwapFace submission | `relay/mjproxy_handler.go:269,610`; `service/midjourney.go:391-409` | helper holds selected lease through read and graceful body cleanup :398,431-449; context deadline :408-409; all returns defer Release | task lookups call `submission=false` intentionally; origin-channel change must bind actual Key/allocation before acquisition |
| Single-channel test | `controller/channel-test.go:281-348,363-407,410-506`; `relay/diagnostic_text.go:108-204` | admitted operation immediately installs `defer lease.Release` :411; failed post-grant reload releases :389/:398/:404; diagnostic transport body defer :238 | A4 currently waits. No auto-disable for local capacity errors; verify immediate categorized reply, no upstream call |
| Test-all / scheduled automatic health check | `controller/channel-test.go:1711-1775,1780-1979`; `controller/system_task_handlers.go` registration | workers call the exact same runChannelTest, result reducer waits workers; bounded system-task context; same deferred Release | background internal user bucket is not a separate pool; inherited queue fault can stall whole health cycle |
| Fingerprint probe / retry | `controller/channel_fingerprint.go:698-792` -> runChannelTest; `service/channel_fingerprint.go:395-482` orchestration | per-probe timeout; per-attempt test owns lease; cancelling run cancels remaining probes; no owner retained during scoring/queued samples | fingerprint run outlives starting HTTP by design, but each probe is counted and bounded; retry must never reuse released owner |
| Upstream model update / manual discovery | `controller/channel_upstream_update.go:247-262,552-628,672-729,930-992` | snapshot helper releases on every failed type/identity/cap check; caller defers :648/:703/:726; selected Key union uses separate waiter per worker :892 | saved ID always uses saved allocation; typed outbound key is not capacity identity; no outer+inner double lease |
| Provider model-list/chain / Gemini / Ollama | `channel_upstream_update.go:638-670,732-839,1036-1092`; `controller/channel.go:3434+` | outer snapshot lease until model list complete; management sender returns wrapper body whose Close releases only its own optional lease | requests made inside already-held lease pass nil admission intentionally; test one slot not two and cancellation on all pages |
| Codex model list / Wham usage & reset credits | `service/codex_channel_models.go:192-306`; `controller/codex_usage.go:73-98,232-275` -> management sender | service response body Close owns lease. Before credential refresh the first body already closed; retry obtains fresh owner | external GitHub version lookup / OAuth exchange is not a channel-generation slot; source Key revision fence retained |
| Balance/plugin balance/inference/ratio sync | `controller/channel-billing.go:649-694,701-789`; `channel_balance.go:267-274`; `channel_inference.go:145-228`; `ratio_sync.go:273` | operation-held leases for multi-exchange balances; inference one wrapper per endpoint; management body Close delegates release | limit/membership edits need same no-drain immediate behavior; don't add nested acquisition while outer operation owns one |
| Request plugins | `relay/requestplugin/relay.go:56-114,151-224,338-472`; `reply.go:80-121`; `report.go:255-389` | ingress before admission: none to release; request/outbound/egress/reply inside attempt: Relay deferred release; reply stop cancels child; report off-path after lease finishes | report queue and external moderation/logging HTTP have their own bounded lifecycle and no channel credentials; do not count them as another channel owner |

## Exit matrix (owner must remain until these operations complete)

| Exit | HTTP/stream attempt | Test/management | Responses/realtime socket | Native task submission |
|---|---|---|---|---|
| Success / normal stream end | adaptor/scanner closes body, joins its workers; finishReply; inner Release | test scope Release; management body Close (not just Read EOF) | completed turn retains connection owner; physical socket close releases | submit body closes; per-attempt Release; no slot during durable remote job observation |
| Upstream status / parse error | status error reader/adaptor closes response; inner Release | diagnosticHTTPError has defer Close; caller Release | failed dial releases pending; fatal session uses shutdown | resp.Body defer then per-attempt Release |
| Client abort | lease request context cancels HTTP; scanner closes and joins; then Release | canceled waiter removes ticket and raced grant; issued body must Close | context callback/shutdown closes both peers then releases | normal submit canceled; explicitly detached native SSE and protocol submission continue under own deadline/lease |
| Deadline / first-byte/idle timeout | transport/scanner returns then Release | management/test deadline, same cleanup | Responses idle sets closeCode, shutdown releases; Volc TTS lacks this (A10) | host protocol/native SSE deadline bounds detached stream; body closer/owning attempt release |
| Panic | outer Relay defer established immediately after grant, protects pre-attempt setup | test function defer; management function defer releases until body transfer; after transfer caller must defer Close | runRequest/runCall recover; pending release or shutdown target release | outer executeTaskSubmission defer covers diagnostics/setup panic after grant |
| Retry new channel / Key | old attempt release once before next; grant-policy failure releases before retry | identity/cap reload failure releases; retry never redraws after grant | failed dial owner released before selection; established connection never swaps pool silently | prior submit Release before retry; locked-channel retry must choose and freeze its real allocation |
| Kill | no Go defer runs: only Redis TTL can recover | same | same | same |
| Redis process restart / network loss | no local fallback; lost owner cancels provider; reconnection must recover without SQL epoch | immediate unavailable with error class, no wait/dead peer gate | lease cancellation must close the physical socket; old token cannot renew/release successor | detached stream restores lease-loss cancellation, not client cancellation; terminal billing remains unchanged |

## Display and metrics audit

- Channel endpoint: `controller/channel_concurrency.go:34-100`, mounted `/api/channel/concurrency` in `router/api-router.go`. Reads SQL setting independently from Redis total; current A12 denominator problem remains.
- Core samplers: `service/channel_capacity_metrics.go:40-125` channel, :130-198 group, :220-325 Key. Channel/Key read the aggregate ZSET; group read additionally consults durable HASH recorded count and local lease registry. `hasLostChannelCapacityOwner` can make local and peer availability disagree; it must never become a hidden admission switch.
- Route Key response: `controller/model_key_route.go:77-139` separately samples channel and Key; resolves per-Key/group denominator through `model/model_key_route.go:493-513`. It currently reports a grouped Key's **own** current with the whole group cap, not shared group occupancy; R44 total must deduplicate pool IDs and expose what the number covers.
- Group management/status: `controller/channel_concurrency_groups.go:32-52`, `controller/channel.go:2652-2655,2865`; sample pool itself, not sum based on today's membership (old in-flight work can remain attached to previous pool).
- Cards/table/detail share `use-channel-concurrency.ts:58-178`, 5-second polling, receipt-age staleness, hidden-tab pause. Context/cell `channel-concurrency-context.tsx:65-201`; drawer `channel-concurrency-summary.tsx:36-130`. These are UI freshness clocks, not lease expiry authorities.
- Named groups UI and row membership: `multi-key-manage-dialog.tsx:281-306,2835-2856,3144-3156`; components `multi-key-concurrency-editor.tsx` / `multi-key-concurrency-groups.tsx`; status and get-concurrency-groups API. Full UI/test-file review remains in progress, not accepted on partial reads.
- Performance metrics endpoints are not a replacement occupancy source. Final audit must ensure capacity refusals carry atomic evidence into request logs so the below-limit refusal post-deploy check is executable.

## Since-November regressions and required proof

| Historical evidence | Failure class | Required rewrite property | Executable red/green gate |
|---|---|---|---|
| `60da6a512` (Nov16), `8a9f6ce61` (Nov20) introduced limits/display; `62ff9d69c`, `0561af97b` fixed failed cleanup | ghost owners after failed/ambiguous Release; display uses different set/state | same TTL leases; explicit release retries only its token; sampling excludes expired tokens at Redis TIME; no permanent count | retained before-write and lost-reply network-boundary release tests, plus real kill+30s TTL test on production allocation path |
| `2eda29549` queue (Nov20), `8f222f4cb` Dec7 (#39) | queued and WS owner loses stable Key attribution / renewed alias / release successor | queued grant binds exact allocation before use; one counted owner; no reacquire/redraw; session owns WS lease | selected-session and queued-attribution replay/expiry/cancel/double-release tests with IDs >2^53, **also selected private/group production pools**, not Revision=0 fallback only |
| `dcfba0e3f` Dec9 SQLite writer reservation | read-to-write transaction upgrade deadlock under concurrent admissions/config writes | admission performs no participant/policy SQL writes; configuration transactions still reserve writer before read and use existing lock ordering | simultaneous actual SQLite requests and config mutation, plus concurrent MySQL/PostgreSQL row behavior; no test that merely checks the SQL text |
| `7b1a427b8`, `cab65b925` durable pool rollout, R42 production #67 | never-expiring active boot/pending/recorded count drain gate | DB rows inert for admission; TTL alone frees owners/waiters; new config immediate; no out-of-band retirement needed | seed dead participants+pending control HASH, kill/restart gateway, change group/limit while another request is held; assert immediate current policy and recovery by TTL on all engines |

## Required tests that actually falsify the inspected old design

Use existing suitable suites; reviewer does not write implementation or test source. p4 authors tests separately; root pushes tests first and records named behavioral red in Actions before implementation.

1. **F1 killed lease owner, each pool kind**: real gateway A and B share one DB/Redis; A holds a blocked real upstream attempt (ordinary allocation with positive Revision). SIGKILL A without deferred cleanup. At/before one lease TTL B can get that pool, channel/group/Key readings reflect remaining owners. Assert SQL boot rows not retired manually. Old selected pool fails at A2/A1. A direct helper with no Revision only tests legacy Lua and cannot satisfy this.
2. **F2 dead DB participants/pending**: insert old active/retired/dead rows and pending fingerprint; zero shared live leases; new relay/test/fingerprint reaches permitted upstream under current finite config. Old code fails locally at A1. Run channel/default, independent and named-group variants on SQLite/MySQL/PostgreSQL+Redis.
3. **F3 in-flight config change**: retain two real requests; raise/lower same pool, switch one Key into/out of group/private/default, remove group. New admission follows new rule before old response finishes; old requests finish normally; unchanged pools continue. Verify no new generation resets/DELs live set, no WebSocket policy close. Old code fails A1/A8. Assert meaningful new-limit admission, not merely a rejected extra request when old occupancy is already above the reduced limit.
4. **F4 count vs admission**: both gateway processes submit >N entrants behind a deterministic upstream barrier, retain all grants, sum exact accepted pending requests and compare both nodes' real HTTP concurrency/group/Key responses. Every saturation event includes current>=limit for the affected pool; total denominator deduplicates group/shared pools. Release/cancel subset and repeat. Old design's DB/local state and A12 produce mismatches. Reads at different times are not required to be equal during unbarriered churn.
5. **F5 actual Redis restart mid-request**: restart a dedicated real Redis process/container (not only SCRIPT FLUSH or closing a client), keep gateway A/B alive; finite owners terminate safely on lost ownership, neither node waits on DB drain/old control count; healthy traffic resumes within one TTL, then run barrier load again. Include default/private/group, cold coordinator initialization, reconnect and kill one node. Old pool gate fails A2/A1.
6. **F6 killed waiter**: A queues behind a held owner, dies; release owner's real response; B keeps serving available capacity after <=30 seconds, not after queue max timeout. Old ticket path fails A3. Exercise default/private/group; no manually overwriting ticket score to simulate short TTL only.
7. **F7 enforcement off**: finite N already occupied, stale SQL pending/participant/control records, waiters and Redis error. Start configured `CHANNEL_CAPACITY_ENFORCEMENT=off` gateways; new traffic must execute/count where possible without capacity rejection or lease-loss cancellation. Off paths include Relay, tests, fingerprint, native task, realtime and Responses sockets. Old code ignores env.
8. **F8 cancellation reaches actual network**: blocked provider-plugin converter HTTP first/follow-up, Dify/Replicate upload, Volcengine TTS socket; cancel client and separately invalidate finite lease. Upstream observes close, handler exits, owner released or TTL removed; successor is unaffected by stale cleanup. Old code fails A9/A10/A11. Test underlying connection/closure, not just an API error or context field.
9. **F9 replay and cleanup**: retain existing actual lost-reply socket tests, exact owner/alias attribution, no lease resurrection, no foreign/successor release, detached native stream handle lifecycle, panic cleanup, queue grant/cancel race. Extend to pool path and configuration changes. Do not delete meaningful old coverage just because the mechanism is simpler.
10. **F10 route ordering**: save custom order low-priority B before high-priority A; append unlisted channels C(priority300)/D(priority200) after save; actual requests try B,A,C,D under controlled capacity/upstream results (with zero ordinary retry budget for admission-only failover), cache on/off, pins/strict/preferred boundaries unchanged. Existing model tests protect data ordering, but final actual route behavior must remain covered.

### Current authored/CI evidence gaps

- `service/channel_capacity_test.go:206-212,260-292` and new group helper :478-494 explicitly assert the **opposite** of F1/F2/F3: freeze unaffected pools, refuse expired owner evidence and retain a dead peer gate. Preserve valid no-overbooking/owner-specific checks but replace this obsolete drain contract with executable R42 regressions.
- Same group helper :368-388 uses two redis.Client values inside **one** process and swaps global common.RDB. It shares boot ID/local policy and is not the required two-gateway proof.
- Existing TestChannelCapacityRedis helper :552-565 constructs `ChannelAllocation` without Revision, so many cases take legacy fallback via `AcquireSelectedChannelCapacity:654-658`, not selected-pool Lua. Actual full-Revision production path needs separate fault proof.
- `.github/workflows/ci.yml:1094-1097` runs the existing pool matrix. :650-653 runs lost-reply Redis tests. No two real gateway process/kill/restart capacity test is wired in the inspected workflow.
- Playwright `key-concurrency-groups.spec.ts` covers desktop1440/mobile375 create/assign/edit/delete/reload with idle0, not nonzero shared concurrency or two-node display. `key-concurrency.spec.ts` preserves null/0/positive per-Key controls. Authored specs are not observed runtime evidence.
- Missing Redis/SQL DSNs currently skip matrix branches. Final CI must reject missing/skip/fail branches and record exact source SHA, engine versions and commands rather than infer proof from overall green.

## Rollout and final-SHA acceptance

- Root must reconcile the final PR against **latest main**, obtain exact final head and tested-merge parents, and request p5's final diff/source review. All A-items and F1–F10 must be linked to their exact test and final Actions result; WIP review cannot authorize merge.
- Old #67 gateways must not remain serving during a lease-layout migration that they do not understand. Never clear/reset global live Redis sets while old admitted work still runs. New logic must ignore stale old SQL/control evidence without requiring a database mutation. Rollback must state whether old images understand newly written group metadata/lease keys.
- Required real SQLite/MySQL/PostgreSQL+Redis matrix includes five failures for default/private/group and two real gateway processes sharing DB/Redis, not process-local simulators. Fresh and latest-released upgrade startup twice must preserve keys/revisions/groups/history. Root records exact versions/run IDs/commands.
- After release, root runs the required deployed one-request-per-enabled-channel-group probe and verifies zero saturated events whose atomic live count is below the corresponding limit. Publication alone is not deployment acceptance.
- This report will be amended against new source and final SHA. Current blocking findings are not presented as an opinion about unseen rewritten code.

STATUS: IN_PROGRESS — initial full-chain inventory and confirmed counterexamples released to root/p4; final rewrite, complete remaining source/test reads and final-SHA/hosted proof review continue
