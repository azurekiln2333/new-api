# Fingerprint snapshots, scheduling and privacy-safe model indicators

## Boundaries and owners

Backend owns `model/`, `controller/`, `service/`, `router/`. pZ owns all `web/`, E2E and locale changes. No usage-log changes, no replacement fingerprint detector, no change to relay routing or billing. Existing fingerprint preview/start/Key admission/paid probe and pinned local detector remain authoritative. Snapshot persistence is a separate, primary-only projection; it stores no prompt, reply, credential, URL or channel name.

## Frozen HTTP contracts (all timestamps Unix **seconds**)

Every successful route uses `common.ApiSuccess`, i.e. `{success:true,message:"",data:...}`. Errors use the existing `{success:false,message:...}` envelope, with HTTP 400 invalid input, 403 forbidden, 404 missing channel/snapshot, 409 stale preview/run or overwrite confirmation, 503 CPU pause/capacity. Do not infer success solely from HTTP 200.

### Public selected-group projection

`GET /api/model-fingerprints?group=<exact concrete group>&model=<optional exact requested model>` uses the same `HeaderNavModuleAuth("pricing")` policy as `/api/pricing` and existing optional viewer resolution. It returns `data:{items:PublicModelFingerprint[]}`. Each item has **exactly**:

```ts
{ model_name: string; match_percent: number; min: number; max: number; sampled_at: number }
```

No channel identifiers/names/counts, Key metadata, upstream identity/mapping, mismatch alerts, errors, prompts/replies or run locators enter the public DTO. Missing/`all`/`auto` has `items:[]` (no concrete selected group). An explicit inaccessible/unknown concrete group is rejected, never widened. Reuse `IsUserSelectableGroup` for authorization. The client keys the request by concrete selected group + viewer identity/role/session and cancels obsolete reads; never put this data into the global pricing cache.

Freshness is fixed at 24h, inclusive lower bound; future timestamps are excluded. Resolve the highest effective model/group priority among **current public usable enabled channels**, using existing override semantics. Only that tier contributes; if it has no valid samples, omit the model. In-tier fresh measured calibrated probabilities are weighted by `Weight+10`. This is reference consistency, not routing/traffic probability. Valid zero remains valid. Failed/inconclusive/cancelled/manual/mixed/uncalibrated samples are excluded.

### Administrator latest per-model snapshots

`GET /api/channel/:id/fingerprint/snapshots` requires AdminAuth + channel read permission. `data:{items:ChannelModelFingerprint[]}` where each item has:

```ts
{
  model_name: string;
  effective_upstream_model: string;
  requested_match_percent: number | null;
  top_matched_model: string;
  top_match_percent: number | null;
  is_routed_mismatch: boolean;
  sampled_at: number;
  status: 'running'|'completed'|'inconclusive'|'failed'|'cancelled'|'manual'|'mixed';
  error_code: ''|'probe_failed'|'reference_unavailable'|'inconclusive'|'cancelled'|'configuration_changed';
  fresh: boolean;
  revision: string;
}
```

`revision` is an opaque snapshot/run fence, not a channel configuration revision. Model IDs are exact strings; no case folding. Untested models are absent, not zero.

`POST /api/channel/:id/fingerprint/recheck` requires AdminAuth + channel operate permission. Body `{model:string}`. Returns `data:{job_id:string,model_name:string,status:'running'}`. It checks active channel/model/current Key capability and the CPU guard; repeated active pair requests return its existing accepted job instead of issuing another paid run. Poll the snapshots read until terminal; the existing fingerprint job endpoint is also available. Errors never include upstream strings or credentials.

### Mapping correction preview / apply

`POST /api/channel/:id/fingerprint/mapping/preview` body `{model:string,remove_requested?:boolean}` (`remove_requested` defaults true). Requires channel write permission in addition to AdminAuth. Returns:

```ts
{
  revision: string;
  model_name: string;
  detected_model: string;
  effective_upstream_model: string;
  previous_target: string | null;
  overwrite_required: boolean;
  remove_requested: boolean;
  models: string[];
  model_mapping: Record<string,string>;
}
```

`POST /api/channel/:id/fingerprint/mapping` body `{model:string,revision:string,remove_requested?:boolean,confirm_overwrite?:boolean}` returns the same preview shape for the committed change. Preview revision binds exact latest snapshot and current relevant channel/Key configuration, target and removal choice. Apply revalidates inside `UpdateChannelConfigAtomic`'s channel lock; stale revision conflicts, overwrite requires explicit true, and effective channel + each Key mapping cycles are rejected with `model_mapping_contains_cycle`. Direction is **detected actual -> sampled effective upstream**. Add detected actual to enabled models; optionally remove requested only. Preserve all unrelated rules, Key settings, group policy and model order. The mapping update, models, abilities, secret-free `channel.update` audit outbox and sync commit together; no silent mutation on preview. Audit includes action subtype, channel ID, snapshot revision and changed field names, never mapping values, credentials or probe text.

### Root scheduling settings

`GET/PUT /api/option/channel_fingerprints` requires RootAuth plus explicitly registered settings scopes. Dedicated validated DTO:

```ts
{
  enabled: boolean; // default false
  interval_hours: 12|24; // default 24
  concurrency: 1|2; // default 1
  whitelist: {channel_id:number,model_name:string}[]; // default [], max 100 exact pairs
}
```

Use the existing leased system-task scheduler; no work when disabled/empty, only whitelisted enabled/current pairs. CPU threshold fixed 60%, missing/stale CPU samples fail closed, checked before every paid probe. Scheduled execution uses at most configured 1–2 serial-per-job workers and normal diagnostic admission; lease loss cancels actual upstream work. The configured root actor pays through the unchanged channel-test path; no new free/duplicate settlement path.

## Storage and durable fences

`channel_model_fingerprints` keeps one row per exact `(channel_id,model_name)` identified by a SHA-256 digest of length-safe encoded identity, never database text collation. The row includes the requested public fields plus private `run_id`, `job_id`, exact configuration digest and measured-Key provenance. All numeric probabilities are finite 0..100 or null; raw scores never become percentages.

Beginning a run locks the owning channel and inserts/replaces a **running** row with a fresh opaque run ID. It captures current mapping/selected allocation provenance and exact configuration digest. Completion locks the same channel then conditionally updates that **existing** row by pair + run ID; it never upserts. It verifies current model, configuration and allocation provenance before publication. Thus deletion/model removal prunes the row in the same transaction and a late completion cannot recreate it, even after remove/re-add (ABA). A newer accepted run replaces the row's run ID and fences older completions. No network call or detector scoring runs under a database transaction.

All four channel deletion model paths prune rows in their own transaction. Models removed from a channel prune exact pairs at the existing atomic/bulk configuration boundary. Metadata-only deletion preserves a still-routable pair; remove-from-channels prunes. A mapping correction invalidates its sampled pair and never reassigns its old percentage to the newly advertised model. Public reads revalidate current enabled channel, exact public group/model eligibility, usable public Key/mapping provenance and config digest; orphan abilities are never contributor proof.

## Verification and rollout

Tests first then implementation without waiting for hosted red. Reuse existing channel controller real-dialect fixture and migration suite; add at most one cohesive backend feature behavior test file. Cover exact-case digest identities, null/zero/invalid probabilities, idempotent migration and existing-data preservation, four deletion paths/rollback, removed-model and late/older-run fences, current selected-group privacy, priority tier and Weight+10, Key/manual exclusions, mapping preview/CAS/overwrite/cycle/audit rollback, OFF/whitelist/CPU/cancellation.

Real SQLite/MySQL/PostgreSQL fresh + actual latest-release upgrade + startup twice remain release gates. Independent LOG_DB receives no snapshot table. Root owns CI workflow/selector changes, commits/pushes and PR integration. Local verification remains paused for 119 -> 130; later use only the approved frozen verify.ps1 wrapper. No test pass or database compatibility claim until actual results are recorded.
