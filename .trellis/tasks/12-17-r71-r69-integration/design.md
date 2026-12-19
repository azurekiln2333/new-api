# Design — R71/R69 clean integration

## Baseline and branch facts

The task worktree is clean and exactly at released `origin/main` `8c72298c483f2b5d379a11023d5363f5a250f11f`. R71 has four commits beyond its merge base and R69 has seven. Their branches are not descendants of main: each contains broad post-main change history, so branch cherry-picks or wholesale file copies would overwrite released fixes. Migrate only target hunks from the named target commits after comparing current source and callers.

## R71 boundaries

- `common/secret_box.go` owns envelope versioning, fingerprinted current/previous key selection, bounded configuration and legacy v1 decryption/rewrap.
- `service/system_instance.go` adds fingerprint only to the current node's existing heartbeat payload and computes live-node mismatch/unreported results from the existing instance registry.
- `controller/system_info.go` exposes a read-only status object on the existing RootAuth system-info group, reusing that group's existing instances route rather than widening authorization.
- `web/src/features/system-info/` displays status using its existing React Query, table/badge, translation and error conventions; no new reusable widget is introduced.
- Tests stay in existing `common/secret_box_test.go`, `service/node_sync_test.go`, one existing controller system-info test if available, and `web/src/features/system-info/__tests__/system-instances-panel.test.tsx`.
- Preserve the main-only DNS/status behavior in `controller/system_info.go`, the instance panel, types, route tree, and all locale entries.

## R69 boundaries

- `service/token_counter.go` computes a request-body byte upper bound after subtracting inline base64 media bytes present in token metadata, while charging those files using the existing media estimate. URLs are not subtracted. Retain body-storage/synthetic-request and exact fallback behavior.
- `service/quota.go` owns a per-Realtime-session cumulative usage accumulator which reserves only the increase to the cumulative quota using `PreConsumeBilling`; `PostWssConsumeQuota` remains the sole final settlement/log path.
- `relay/channel/openai/relay_realtime.go` serializes both socket readers with the accounting state, ignores estimates when authoritative upstream usage exists, accumulates events without upstream usage, prevents late-reader reservations after disconnect, and passes final cumulative usage once.
- Regression tests extend the existing relay Responses billing test, relay request error test, and service text-quota accounting matrix.

## Explicit exclusions

Do not merge either remote branch wholesale. Do not take unrelated edits/deletions outside the R71/R69 commit paths. Do not add dependencies, schema migrations, SQL locking, or database changes. No commits/pushes. No local test/build commands per the urgent verification directive.
