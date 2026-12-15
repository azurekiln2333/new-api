# Research: R44 concurrency POST service, ownership and browser acceptance

- Query: Is `/api/channel/model_key_route/concurrency` served for #126; who owns implementation; what frozen source, Redis schema and R42→R44 handoff exist?
- Scope: internal; main checkout, `E:/MyNewProjects/Temp/new-api-key-concurrency-groups-20261211`, `new-api-model-capacity-integration-20261213`, `new-api-key-routing-notes-20261206`, `new-api-reset-20261212`; additionally the explicitly referenced `new-api-model-capacity-ui-20261212` frontend tree. No full-Temp traversal.
- Date: 2026-12-13

## Findings

### Conclusion: endpoint and backend capacity projection are absent

The requested POST is **not registered in any of the three inspected code trees**. Main `router/channel-router.go:64-66`, and the identical locations in the R42 and #126 integration trees, register only GET order, POST order and POST reset. The existing channel group is administrator guarded at `router/channel-router.go:41-42`; permission declaration/enforcement is centralized at `:20-24`.

`controller/model_key_route.go:106-107` in main still reads channel and Key samples separately for the **existing order response**, then constructs per-Key `concurrency_current`, limit and scope at `:109-132`. This is not the requested same-time model resource union. R42's current order controller also does not provide a separate concurrency handler.

Literal searches for `ReadCapacitySnapshot`, `ProjectCapacitySnapshot`, `CapacityResourceRef` and `CapacityProjection` found no implementation in the specified main/R42/integration service/model/controller scopes. A subsequent complete `*.go` search of the R42 tree also found none of the two exported functions, the new POST path or `TestModelConcurrency`. Existing lower-case internal `readCapacitySnapshot` is a different API.

The #126 frontend **does call the absent POST**: `E:/MyNewProjects/Temp/new-api-model-capacity-integration-20261213/web/src/features/models/model-concurrency-api.ts:328-350` sends `{group, models}` using `api.request`, consumes AbortSignal, and decodes the returned envelope. Its frontend tests mock this HTTP boundary; see the same tree's `web/src/features/models/__tests__/model-key-route.test.tsx:431`.

### Ownership and frozen artifacts

Use `N = E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206` and `R42 = E:/MyNewProjects/Temp/new-api-key-concurrency-groups-20261211` below.

- `N/pi-r44.md:4` assigns frontend/planning to **wAC:p3**, root/Git/integration to **wAC:pJ**, capacity to **wAC:p4**. `N/r42-lease-contract.md:3` identifies p4's unique R42 tree.
- `N/pi-r42.md:117-184` is explicitly **RELEASED INTERFACE / NO IMPLEMENTATION CLAIM**. It freezes the additive service types/signatures and semantics, rather than frozen backend source. `N/pi-r42.md:174-175` declares the planned `ReadCapacitySnapshot(context.Context, []CapacityResourceRef) (CapacitySnapshot,error)` and `ProjectCapacitySnapshot(CapacitySnapshot, []CapacityProjection) ([]CapacityProjectionSample,error)`.
- `N/pi-r44.md:35-63` proposes, but does not deliver, `model.ReadModelCapacityConfigurations`. Model configuration must be credential-free and strictly read-only. pW owns the current binding/candidate eligibility projection; p4 owns canonical capture and pure projection; root assembles the endpoint.
- `N/reset/r44-final-capture-manifest.md:3-14` freezes **13 frontend production paths**, from `new-api-model-capacity-ui-20261212` at capture HEAD `11c8824e4d7623e7b81ff127676083bc8d5aecd9`. The six model files and seven locale files are listed with raw SHA256 at `:30-50`. This is source ready for queued verification, not a backend release.
- Its captured `production-13.patch` SHA256 is `DBEA00C214650B624334A5B76D1D5F8863021FB087FBFCD3F7F49A8140878BAA`; the capture JSON SHA256 is `9AD26E041ADD553FBC5B41CAD00030C3E6617CC631634D162652FB3559B33025`; artifacts are in `N/reset/r44-capture-20261213/` (`r44-final-capture-manifest.md:52-76`).
- The authorized test file is separately captured as SHA256 `EA2E1F2587D579ABC14A283FAF501B9BB74DB654B60E97AAB3B0C11498FF2BA7`; preserved original is `9994318495E233BC8F9AD7AFC4E8003007ACD35EA1AF8B428B6ECE8F54EF48A7`; historical HEAD version is `55D138485DED07A433160AA0E89EE1178BAE86A54E984DE43A226BAADC601B90` (`:16-24`).
- `N/reset/r44-final-static-review.md:67` already explicitly records missing backend implementation; `r44-final-capture-manifest.md:108-110` retains backend, same-source runtime and browser gates as open. No backend implementation freeze was found in the bounded handoff/patch searches.

The persisted contract assigns the backend to p4/pW/root, but does not show a current live worker writing the endpoint; root must check those named panes' current work before assigning it. This research did not control panes.

### Existing Redis and logical resource schema

- `R42/service/channel_capacity.go:44-46`: physical keys are `new-api:capacity:{leases}:epoch:v3`, `new-api:capacity:{leases}:owners:v3` and `new-api:capacity:{leases}:incomplete:v3`. One admitted attempt has one canonical owner, not one owner per constraint.
- `R42/service/channel_capacity.go:159-174`: decimal string identities avoid Lua numeric rounding; Redis TIME defines occupancy; live owners have ZSET score greater than that same Redis time. Owner parsing is `channel:pool:account:nonce|entryID` (`:165-166`).
- `R42/model/channel_concurrency_group.go:139-159`: `CapacityPoolID()` returns 0 for inherited/default, positive stable entry ID for explicit own policy (including explicit zero), negative named-group ID for shared groups. Channel ID remains part of the pool identity. `CapacityLimit()` selects named-group, own, or channel policy accordingly. Names/revisions/credential refresh do not create new identities.
- `R42/service/channel_capacity_metrics.go:27-62`: existing Lua derives channel counts, `P:<channel>:<pool>`, Key counts and Account counts; markers include `X:C:<channel>` and `X:A:<account>`. `:151-153` provides channel+Key sampling from one atomic read; separate group (`:136`) and Account (`:191`) wrappers do not constitute the frozen R44 resource/vector capture.
- Wire resource IDs are `channel:<id>:pool:<signed-decimal>` and global `account:<id>` (`N/pi-r44.md:182`). Pool IDs stay canonical signed-int64 strings. Memberships join `channel_pool_id` to optional `account_resource_id`; no credentials, owner nonce or new Account metadata are exposed.

### Exact R42→R44 service handoff

`N/pi-r42.md:178-182` is the authoritative final contract:

1. Load a bounded credential-free current configuration/binding superset. Preserve management candidate membership, exact model/group and Key scope; administrator-visible bound Keys are not filtered to the administrator's own user ID. `group:""` unions concrete groups. R49 disabled-Key display never changes the graph.
2. **One** read-only Lua capture from v3 owners/markers at **one Redis TIME** returns resource counts and frequency of complete `(channel,pool,account)` vectors, with no token/nonce, second counter or second sample. Include live vectors touching a requested pool **or** Account, including outside-model/channel occupancy.
3. Run pW's authoritative pure Account eligibility filter at that captured `SampleTime`; pure `ProjectCapacitySnapshot` produces U = unique relevant owner union, L = configured integer max-flow, R = residual integer max-flow. U+R need not equal L; outside-load example U3/L3/R2 is valid.
4. Recheck configuration graph identity after capture without holding SQL locks across Redis. Changes yield `config_changed`. Missing reads/markers are unavailable, never zero.
5. Bound complete calls to 200 projections, 4096 distinct resources and 4096 edges. Do not split a model graph across sample times. Counts/flow must stay within 2^53−1; overflow is unavailable.
6. Return `configured_limit`, `configured_remaining`, `effective_limit`, `effective_remaining`. Off means counting only: known nonempty graphs retain configured L/R but effective bounds become unlimited; empty graph remains finite 0/0; unknown remains unavailable.

### HTTP contract and schema drift to avoid

Planned read-only POST: channel AdminAuth + ChannelRead permission declaration + DisableCache; bounded 256KiB JSON; 1..200 exact model IDs, at most 255 Unicode code points each; group at most64, no `auto`, explicit empty group preserved, valid UTF-8/no NUL, first-seen exact dedup (`N/pi-r44.md:151-153`). These are requirements; no controller implementation enforces them yet.

Current integrated decoder/types are the concrete frontend schema: `web/src/features/models/model-concurrency-api.ts:35-66,123-157` and `types.ts:547-614`:

- Envelope data: `sample_time: number|null` (Redis milliseconds), `enforcement: on|off`, `resources`, `memberships`, `items`.
- Item: exact model/group, independent `config_revision`, nullable current, four tagged bound fields, cluster scope, known/partial/unavailable state, closed error_class, resource_ids and membership_ids.
- Bound: `{kind:finite,value:number}`, `{kind:unlimited}` or `{kind:unavailable}`. Resource carries its own nullable current/configured bound/state.
- Errors: coordinator_missing, coordinator_unavailable, invalid_response, incomplete, config_changed, scope_unavailable, graph_too_large, configuration_unavailable, count_out_of_range.

The earlier proposal in `N/pi-r44.md:167-168` says **enforced_***. That wording is superseded by p4's final contract at `N/pi-r42.md:181` and current frontend types `types.ts:574-575`, which require **effective_***. Do not implement the earlier field spelling.

### Browser coverage: existing routing tests do not accept R44

A literal search across main, R42, original R44 UI and #126 integration `e2e/` found **zero** references to the new POST, `Model concurrency`, `Counting only` or `configured_remaining`.

Current #126 integration `e2e/web/tests/model-routing.spec.ts:26-27` covers disabled-Key full-order drag at1440/375; `:194-195` covers deleted groups; `:739-859` observes the older **GET /api/channel/concurrency**, including offscreen pause. It does not hold real generation requests and assert new model U/L/R headers.

`N/pi-r44.md:218` describes the unimplemented real-browser acceptance: extend that existing spec at1440/375, hold two actual generation requests using an external upstream barrier (no mocked product capacity API), assert selected-model/group live/limit before/after release, shared-pool and cross-channel Account union, group edits, finite/unlimited/coordinator-failure states, saved full order/priority/disabled-Key drag/reload, screenshots and no horizontal overflow.

`N/pi-r44.md:204-214` separately defines missing backend named suites and real SQLite/MySQL/PostgreSQL+Redis/two-gateway acceptance. Existing mock frontend passes cannot establish those contracts.

## Files found

| File | Purpose |
| --- | --- |
| Main/R42/integration `router/channel-router.go` | Definitive route declarations; new POST absent |
| Main/R42/integration `controller/model_key_route.go` | Existing order projection; not model-capacity endpoint |
| R42 `service/channel_capacity.go` | Canonical v3 owner schema/admission clock |
| R42 `service/channel_capacity_metrics.go` | Existing samplers; new exported graph capture/projection absent |
| R42 `model/channel_concurrency_group.go` | Stable signed pool identity and current policy |
| `N/pi-r42.md` | Final additive R44 owner/service contract, interface-only |
| `N/pi-r44.md` | HTTP/configuration/acceptance plan; frontend owner and dependency boundaries |
| `N/r42-lease-contract.md` | Global Account and canonical lease integration contract |
| `N/reset/r44-final-capture-manifest.md` | Frozen 13 frontend sources plus separate test capture |
| `N/reset/r44-final-static-review.md` | Static findings and explicit backend/browser outstanding gates |
| Integration `web/src/features/models/model-concurrency-api.ts` / `types.ts` | Exact HTTP consumer and wire schema |
| Integration `e2e/web/tests/model-routing.spec.ts` | Existing routing browser coverage; no new endpoint assertions |

## Related specs

- `.trellis/workflow.md`: researched in the supplied active task, persist findings.
- `.trellis/spec/backend/index.md`, `error-handling.md`, `node-coordination.md`: admission and coordinator ownership/fail-closed contracts.
- `.trellis/spec/backend/model-identity.md`: exact public identity, current model/Key scope and no catalog failure-as-empty.
- `.trellis/spec/frontend/model-selection.md`: actor/session privilege cache masking and AbortSignal conventions.
- `.trellis/spec/guides/cross-layer-thinking-guide.md`: verify one contract across backend producer and frontend consumer.
- `.trellis/tasks/12-08-agent-work-takeover/prd.md:175-195`: R42 source/incident constraints, R44 built after R42.

## External references

None consulted: this is bounded internal source/handoff research; no versioned third-party behavior was needed to establish the missing endpoint.

## Caveats / Not Found

- No running server probe, builds, tests, installs, wrapper, Git mutations or pane operations were performed. Endpoint absence is established from inspected route/source declarations, not a captured HTTP404.
- No frozen R44 backend implementation or backend tests were found in the authorized search roots. Contract release and frontend capture are separate evidence.
- Source trees are shared and mutable. File:line statements reflect this read; owners must bind integration/acceptance to the final captured source hashes.
