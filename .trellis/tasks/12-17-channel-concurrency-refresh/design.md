# Technical design — safe manual capacity reconciliation

## Change boundary

**Behavior gap.** The page already samples channel totals every five seconds and Key/model route views use their own live readers. It has no operator-triggered site-wide reconciliation; readings can remain wrong if stale Redis owner entries survive. The repair must be owner-exact and consistent with Team 5's restart mechanism, not a second lease implementation.

**Source of truth and ownership.** `service` owns one canonical Redis lease-member/index protocol and its safe reconciler. Team 5 creates the boot identity and startup purge; this task only invokes that shared reconciler from the admin operation. It does not write lease, member, index, marker, fence, or policy keys itself. The existing Redis ZSET score and Redis `TIME` remain the expiry authority. Reconciliation may remove expired exact ZSET members and exact members of boots proven superseded/offline by that protocol; it never `DEL`s a capacity ZSET or infers death from a missing/failed health read.

**Cross-team interface contract.** The API layer is isolated in a new controller file and calls the single service entry point exported by Team 5 for both startup/manual semantics:

```go
type ChannelCapacityReconcileResult struct {
    ExpiredOwners int `json:"expired_owners"`
    RetiredBootOwners int `json:"retired_boot_owners"`
}
func ReconcileChannelCapacity(ctx context.Context) (ChannelCapacityReconcileResult, error)
```

The type/signature and result JSON tags are now confirmed by `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/team5-concurrency-contract.md`. The reconciler is bounded, context-cancellable, SQL-read-only and errors on incomplete/ambiguous cleanup. No Redis mode returns zero changes without touching instance counters. Redis enabled with no client returns an error. Bootstrap additionally claims this node's new boot before accepting traffic and runs its own same-node old-boot purge through that shared ownership mechanism. Team 5's production implementation remains in progress; no service stub or second reconciler is added here.

The canonical member is `c1:<hex UTF-8 NODE_NAME>:<boot UUID>:<attempt UUID>` with optional existing `|<decimal stable entry ID>` suffix. The owner-index member is `cjson.encode({capacity_zset_key, exact_member})`, scored at the same Redis-TIME expiry, under `new-api:capacity:node:<node_hex>:boot:<boot_uuid>:owners`. Every positive pool, total and marker record is indexed. Cleanup counts primary total owners once, never total+pool+marker copies. A live tagged owner can only be purged before expiry when its same-node current-boot fence explicitly names another boot. A missing fence, heartbeat or index is not proof of death. Legacy untagged owners use existing score/key TTL and must not be assigned to guessed dead nodes.

**HTTP boundary.** Keep `GET /api/channel/concurrency` and its 200-ID contract unchanged. Add `POST /api/channel/concurrency/refresh` under the same `AdminAuth` group with `authz.ChannelOperate`. The request has no body and accepts no IDs/owner/node values. After service reconciliation succeeds, return only safe summary counts. The frontend then re-reads each active channel page in the existing 200-ID batches; endpoint does not create a second count projection.

**Read projection ownership.** Team 6 p42 is extending `controller/channel_concurrency.go` and `service/channel_capacity_metrics.go` for channel/Key/group samples. This task does not edit those files. Manual refresh awaits that projection and triggers the existing query owners, rather than rebuilding totals in a new handler.

**UI invalidation and races.** `ChannelsProvider` owns the action so toolbar, channel cards/details, and mounted dialogs share one mutation. It cancels in-flight concurrency, Key-status, and model-route query families before the POST. On success it invalidates active channel concurrency queries and mounted model-route reads, and increments a provider refresh generation so the currently open multi-Key dialog reloads its own non-React-Query status snapshot. Its existing request/session generation guard remains authoritative; refresh response never writes reading values into component state. React Query's key scoping and cancellation prevent a stale pre-refresh request overwriting a newer sample after page/filter/session changes. One mutation promise/loading state prevents duplicate clicks.

**UI components.** Reuse `Button`, `Tooltip`, shared permission helpers, `lucide-react` refresh icon, existing `toast` pattern, and the current channel toolbar; no new UI primitive or generic refresh component.

**Tests.** Add one focused controller test file for the new endpoint/service delegation, batch/site-wide contract, Redis failure/unknown behavior and response privacy; extend `router/channel_router_test.go` for permission declaration. Extend existing `table-refresh.test.tsx` for loading/success/error/duplicate and query race behavior; add one Playwright spec under `e2e/web/tests/` for the real page and existing root login helper. Team 5 owns restart fencing and member-set tests; p42 owns Key/group projection behavior. The integration acceptance checklist cross-links those named tests without duplicating their implementation.

## Expected files

- `controller/channel_concurrency_refresh.go`: dedicated controller so p42's GET/read projection changes remain disjoint.
- `controller/channel_concurrency_refresh_test.go`: endpoint contract and error regressions.
- `router/channel-router.go`: add only the guarded POST registration.
- `router/channel_router_test.go`: ensure the action permission boundary.
- `web/src/features/channels/api.ts`: typed POST wrapper.
- `web/src/features/channels/components/channels-provider.tsx`: single refresh/invalidation orchestration and generation.
- `web/src/features/channels/components/channels-primary-buttons.tsx`: visible authorized toolbar control, loading and translated feedback.
- `web/src/features/channels/components/dialogs/multi-key-manage-dialog.tsx`: reload current status when provider generation advances; preserve existing session/request guards.
- `web/src/features/channels/components/__tests__/table-refresh.test.tsx`: interaction/race tests.
- `e2e/web/tests/channel-concurrency-refresh.spec.ts`: actual admin page behavior and authorization.
- Seven `web/src/i18n/locales/*.json`: only new user-facing keys.
- Task-local `.trellis` planning artifacts and external handoff only.

No edit to `web/scripts/add-missing-keys.mjs`, existing GET reader/controller projection, admission paths, Redis scripts, model/SQL schema, or Team 5 files.
