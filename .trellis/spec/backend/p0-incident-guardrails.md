# P0 Incident Guardrails (2026-12-16 Production Outage)

> Language: English. This file is the canonical record of the 2026-12-16/17
> catastrophic production outage (rolling restarts, cluster-wide 503/429
> livelock, administrator console lockout, frozen queues and blind monitoring)
> fixed in PR #174, #175, #176 and #177. Any change that reintroduces one of
> these failure classes MUST be rejected in review.

## 0. Scope / trigger

Read this file before editing any of:

- channel capacity admission, wait queues, participant/policy/drain state
  (`model/channel_capacity_policy.go`, `service/channel_capacity.go`,
  `service/channel_capacity_policy.go`, `service/channel_key_capacity.go`,
  `service/channel_key_wait.go`, `service/channel_wait.go`)
- database DSN / lock configuration (`model/main.go`)
- console / login / pre-auth rate limiting (`middleware/rate-limit.go`,
  `middleware/email-verification-rate-limit.go`, `router/api-router.go`)
- system telemetry (`common/system_monitor.go`, `model/instance_resource.go`)
- runtime option snapshots and the external API master switch
  (`model/request_policy.go`, `model/option.go`, `controller/option.go`,
  `middleware/relay_api_gate.go`, `router/*.go`)
- Responses WebSocket lease lifecycle (`relay/responses_websocket.go`),
  batched accounting (`model/utils.go`, `model/audit_outbox.go`) and raw
  request capture (`model/log_request_blob.go`)

## 1. Hot-path DB row locks and immortal `boot_id` drain barriers (PR #176)

Root cause: every admitted request serialized on `SELECT ... FROM channels ...
FOR UPDATE` inside a database transaction (SQLite deferred transactions also
upgraded to writer), and a process boot's participant row written in SQL was
treated as durable drain proof. A dead, partitioned or restarting boot stayed
`active = true` forever, so every policy/generation change waited on it, and a
1-second background poller walked all channels holding the process policy
mutex. One admin save or one dead pod froze admission cluster-wide.

### Forbidden

- `lockForUpdate(tx)` / `SELECT ... FOR UPDATE` on `channels`, `options`, `users`
  or any other shared configuration row in per-request admission, wait grants,
  or capacity release.
- Holding the process-wide `channelPoolPolicies` mutex (or `policy.mu`) while
  running a DB transaction or waiting on durable participant/generation state.
- Any SQL liveness/drain barrier keyed by `boot_id` without a TTL, or an
  admission decision that depends on durable `pending_fingerprint`,
  `generation` or participant `active` state.
- A periodic poller over all channels to advance policy or drain state.
- Removing, weakening or overriding the PostgreSQL default lock guards from
  `model/main.go` (`defaultPostgresLockTimeout = "10000"`,
  `defaultPostgresIdleInTransactionTimeout = "60000"`, appended by
  `withPostgresLockTimeouts` to both primary and log DSNs while preserving
  explicit operator values).

### Required

- The live Redis TTL ZSET is the sole multi-node runtime concurrency authority
  (`channelCapacityLeaseTTL = 30 * time.Second`; `channelPoolAcquireScript`,
  `channelCapacityAcquireScript`, `channelCapacityRenewScript`,
  `channelPoolRenewScript`, `channelPoolReleaseScript` in
  `service/channel_key_capacity.go` / `service/channel_capacity.go`). A dead
  boot's entries expire on their own.
- `model.EnsureChannelCapacityParticipant(ctx, channelID, bootID, database)`
  is lock-free (`clause.OnConflict{DoNothing: true}` insert) and is visibility
  metadata only: admission ignores the registration result (its error never
  rejects admission), but the first request per channel per boot waits for the
  insert to return. Registration is tracked per `channelID` per boot; the first
  request for each cold channel synchronously waits for its INSERT to return
  after the process mutex is released, bounded by the independent admission
  timeout (default 3000 ms), and with no database connection available the
  wait is for the connection pool. First access to two channels performs two
  inserts; do not describe this as once per boot with no waiting.
- `UpdateChannelCapacityParticipant` / `RetireChannelCapacityParticipantTx`
  remain only as explicit administrative/fixture tooling; they are never on
  the request admission path. `channelPoolPolicy.drain` is a no-op and
  `FlushChannelCapacityDrains` has nothing to poll.
- Lua scripts MUST pass `KEYS[]` in exactly the positions the script reads
  (`channelPoolAcquireScript`: `KEYS[1]` attributed pool set, `KEYS[2]` counted
  pool set, `KEYS[3]`/`KEYS[4]` optional wait queue/global keys). A script must
  never return a false `-2`/error for unlimited channels or a Key pool switch;
  unlimited leases are counted without a cap (`channelCapacityCountAdmitScript`,
  `channelPoolTelemetryScript`).
- `channelPoolPolicy.resolveTarget(ctx, allocation, matchEntryOnly)`:
  direct admission (`AcquireAllocationChannelCapacity` /
  `acquireAllocationChannelCapacity`) passes `matchEntryOnly=false` and stays
  strict on revision and key; queued waiters
  (`service/channel_key_wait.go`) pass `matchEntryOnly=true` so an entry whose
  credential/revision changed while queued still resolves to the fresh
  snapshot, is granted when capacity frees, and is then rejected as stale
  instead of hanging in the queue.

### Required regression tests

`service/channel_capacity_test.go`:
`TestChannelCapacityAdmissionIgnoresChannelRowLock`,
`TestChannelCapacityStalePendingAndDeadBootsDoNotBlock`,
`TestChannelCapacityRedisStaleLeaseSelfHeals`,
`TestChannelPoolRedisScriptsRenewQueueAndUnlimitedSwitch`;
`model/migration_dialector_test.go`: `TestPostgresDSNLockTimeoutDefaults`.
Existing `TestChannelDiagnosticReadmissionUsesCurrentCapAndPolicy`
(`controller/channel_test_request_test.go`) and the capacity/drain race
selectors (real Redis) stay green.

## 2. Rolling-restart ghost wait queues, single-waiter caps, and WS lease leaks (PR #175)

Root cause: queued Redis wait tickets carried the full wait deadline (up to
minutes) as their ZSET score, so a pod killed or restarted mid-queue left ghost
tickets at the queue head that blocked every peer until they expired. Shutdown
did not remove this node's tickets before HTTP drained. A one-waiter-per-channel
cap turned single-digit concurrency into 429 queue-full. Idle Responses
WebSocket connections held capacity leases, and a closing reader could release
a lease installed for a newer target. Batch accounting silently dropped deltas
on failed flushes and the raw-capture write queue was unbounded.

### Forbidden

- Static long wait-ticket TTLs without heartbeat renewal.
- Omitting `service.ShutdownChannelWaiters(ctx)` before `srv.Shutdown(ctx)` in
  `main.go`.
- Capping waiters per channel to 1, or any default below
  `CHANNEL_WAIT_MAX_REQUESTS` (default 1000, max 10000) /
  `CHANNEL_WAIT_MAX_PER_USER` (default 20, max 1000).
- Releasing a WebSocket capacity lease without checking `s.target == closedTarget`
  under `s.connectionMu`, or keeping a lease on an idle upstream socket.
- Silently discarding a failed batch delta flush, integer-overflowing batch
  deltas, quietly dropping audit events without an event id, or growing the raw
  request write queue without a byte budget.

### Required

- `channelWaitTicketLeaseTTL = 10 * time.Second`; `renewTickets()` pipelines
  `channelWaitRenewLua` for every live entry on each coordinator tick and never
  revives a removed or expired ticket.
- `ShutdownChannelWaiters(ctx)` sets `globalChannelWaitShuttingDown`, removes
  this node's local and Redis tickets within `channelWaitShutdownTimeout = 2s`,
  fails parked callers, and wakes peers; it runs on `SIGINT`/`SIGTERM` before
  the HTTP server drains. `register()` re-checks `globalChannelWaitShuttingDown`
  under `c.mu` after the Redis registration.
- `releaseIdleConnectionLease(closedTarget)` in
  `relay/responses_websocket.go` frees the upstream slot when the reader sees
  an idle upstream close, and only when `s.target == closedTarget`.
- `batchDeltaSaturate` / `requeueBatchDelta` in `model/utils.go` saturate on
  overflow and put failed deltas back; `updateChannelUsedQuota` and
  `updateUserQuotaUsedQuotaAndRequestCount` return their error.
  `EnqueueAuditEventTx` rejects a blank event id with
  `ErrAuditEventIDRequired`. Raw capture uses `requestRawQueueBudget()` (at
  least `requestRawQueueBytes = 32 MiB`, never below the configured capture
  limit) and a bounded `requestContentDropTimeout = 10s` drop marker.

### Required regression tests

`service/channel_wait_test.go`:
`TestChannelWaitRedisShortLeaseExpiresDeadHeadAndRenewsLiveWaiter`,
`TestShutdownChannelWaitersReleasesLocalQueueAndNotifiesWaiters`,
`TestShutdownChannelWaitersRemovesRedisTicketsAndUnblocksPeers`;
`controller/responses_websocket_test.go`:
`TestResponsesWebSocketReleasesSlotAfterIdleUpstreamClose`;
`model/quota_reserve_test.go`: `TestBatchUpdateRequeuesFailedStore`,
`TestRequeueBatchDeltaSaturates`; `model/audit_chain_test.go`:
`TestEnqueueAuditEventRejectsMissingEventID`; `model/log_request_session_test.go`:
`TestRequestRawDropMarkerRecoversAfterFailure`,
`TestRequestRawQueueBudgetFollowsCaptureLimit`.

## 3. Admin rate-limit lockouts, buffered SSE wrappers, and coupled telemetry (PR #174)

Root cause: shared IP and per-user rate-limit buckets applied to signed-in
administrators and root, so an overloaded console locked the operators out of
the console they needed to fix it. A post-handler bucket wrapped
`gin.ResponseWriter` in a buffer that did not implement `http.Flusher`,
breaking SSE; pre-auth buffers also executed write handlers such as
`/api/user/register` before rejecting. `LoginAttemptRateLimit` charged
successful logins and could commit a response twice, and
`StartSystemMonitor()` skipped CPU/memory sampling entirely whenever
`monitor_enabled` was off, leaving operators blind while overload protection
was disabled.

### Forbidden

- Rate-limiting an enabled `Role >= RoleAdminUser` console account on any
  console bucket or pre-auth IP bucket.
- Wrapping an SSE-capable `gin.ResponseWriter` in a writer that does not
  implement `http.Flusher`, or installing any response buffer on routes that
  stream.
- Running a route handler (side effects such as registration) before a
  rate-limited anonymous caller is rejected.
- Counting successful logins, malformed bodies, challenge hand-outs or OAuth
  redirects against the login allowance, or committing the buffered response
  twice.
- Tying `StartSystemMonitor()` CPU/memory/disk sampling, or
  `SystemStatus.CPUValid()` / `MemoryValid()`, to `monitor_enabled`.

### Required

- `rateLimitBypassRole(c)` exempts only server-side authenticated console
  admins: `id > 0`, not a relay route (`RouteTagKey == "relay"`), no
  `token_id`, valid role `>= common.RoleAdminUser`. Relay tokens and
  `TokenAuthReadOnly` API keys keep their buckets.
- `peekConsoleSubject(c)` validates a console JWT or scoped PAT before an
  unauthenticated IP limiter runs, skips `sk-` keys, and returns false when
  `model.DB == nil`. `preAuthRateLimit(limit, adminOnly)` rejects anonymous
  rate-limited callers before the handler runs and never buffers the writer
  for exempt callers.
- Login limits count only rejected credentials: handlers call
  `middleware.MarkLoginAttemptFailed(c)` on failure (password, 2FA/passkey
  verification, passkey login, password reset); `LoginAttemptRateLimit()`
  checks the IP (`"CT" + ClientIP`) and hashed-account buckets
  (`loginAttemptAccountKey`) before the handler, buffers only the login
  handler's response, charges after it, and commits once.
- `StartSystemMonitor()` samples CPU/memory/disk every
  `systemMonitorInterval` regardless of `monitor_enabled`; the switch only
  gates overload marking (`SampledEnabled` records the switch state).
  `BuildInstanceResourceSummary` reports a disabled monitor with real readings
  as healthy rather than `InstanceStatusDisabled`.

### Required regression tests

`middleware/rate_limit_test.go`:
`TestAuthenticatedAdminsAreExemptFromConsoleRateLimits`,
`TestLoginAttemptRateLimitCountsOnlyRejectedCredentials`,
`TestPreAuthRateLimitAbortsBeforeHandlerAndPreservesStreaming`;
`controller/user_rate_limit_test.go`: `TestLoginRateLimitCountsOnlyFailedCredentials`,
`TestLoginAttemptRateLimitFlows` (both fixtures are fixed to SQLite;
`TEST_TASK_DB_DIALECT=mysql|postgres` does not switch them);
`common/system_monitor_test.go`:
`TestSystemMonitorCollectsUsageWithOverloadProtectionOff`,
`TestSystemResourceSampleValidityRequiresRecentSample`;
`model/instance_resource_test.go`:
`TestInstanceResourceSummaryReportsSamplesWithOverloadProtectionOff`.
The login/register HTTP suites listed above remain SQLite-only; suites that
actually switch on `TEST_TASK_DB_DIALECT` are in
`controller/relay_task_plugin_test.go`,` `controller/task_generic_test.go` and
`controller/task_plugin_test.go` (plus the `service/` account-pool selectors run
by CI's three-database job).

## 4. Asymmetric runtime-snapshot option wiring and relay kill-switch bypasses (PR #177)

Root cause: `RelayApiEnabled` / `RelayApiDisabledMessage` were added to the
atomic `RequestPolicySnapshot` but not to `refreshRequestPolicySnapshot()`'s
key filter. After a restart or a multi-node `SyncOptions` reload
(`LoadOptionsFromDatabase`), the snapshot was rebuilt without the switch and
silently reverted to `true`, reopening the API while it was supposed to be
off. A first version of the gate also authenticated credentials differently
from `TokenAuth` (missing `sk-` handling, `-<channelID>` suffix, `mj-api-secret`
and WebSocket subprotocol), left several relay route groups uncovered, and
denied enabled administrator API keys.

### Forbidden

- Adding any option to `RequestPolicySnapshot` (or another atomic runtime
  snapshot) without wiring it into all of: `IsRequestPolicyOption` /
  `IsRelayApiSwitchOption` (or the equivalent predicate),
  `BuildRequestPolicy`, `refreshRequestPolicySnapshot()`, the dedicated
  `UpdateRequestPolicyOptions` PATCH path, `UpdateOption`,
  `UpdateOptionsBulk`, and the `UpdateOrdinaryOptionsBatch` /
  `updateOptionsBatch` guards. A missing `refresh*` filter makes restart and
  `SyncOptions` revert non-default values.
- Authenticating relay credentials in a gate with logic that diverges from
  `TokenAuth`: it MUST normalize the `sk-` prefix, the `-<channelID>` suffix,
  `Authorization: Bearer`, `x-api-key`, `x-goog-api-key`, `?key=`,
  `mj-api-secret`, and the `openai-insecure-api-key.<key>` WebSocket
  subprotocol.
- Leaving any external relay route group without `middleware.RelayApiGate()`
  before `TokenAuth` (including `/v1`, `/v1beta`, `/:mode/mj`, `/v1/tasks`,
  task-plugin protocol routes, video routes, dashboard `/dashboard/billing`,
  and plugin routes in `router/plugin-router.go`).
- Denying enabled `Role >= RoleAdminUser` API keys when the external API
  master switch is off, or caching admin token decisions.

### Required

- `IsRelayApiSwitchOption(key)` covers `RelayApiEnabledOption` and
  `RelayApiDisabledMessageOption`; every path above treats it like a request
  policy option. `TestRefreshRequestPolicySnapshotPreservesRelayApiSwitch`
  proves `refreshRequestPolicySnapshot()` keeps a non-default value.
- `extractRelayCredential(c)` mirrors `TokenAuth` normalization without DB,
  Redis or body access; `isAdminCredential(key)` checks an enabled user with
  `Role >= RoleAdminUser` only while the switch is off and is never cached.
- When the switch is on, `RelayApiGate()` is a single lock-free atomic read
  (`CurrentRequestPolicy().RelayApiEnabled`). When off, it rejects missing
  credentials immediately, denies non-admin credentials through the bounded
  sha256-keyed `relayApiDisabledDenyTTL = 5s` /
  `relayApiDisabledDenyMaxEntries = 20000` cache, and lets admin/root tokens
  pass to `TokenAuth`. The deny cache is cleared lazily by the first request
  that observes the switch enabled (`relayApiGateEnabled` CAS on
  `relayApiSwitchWasEnabled`, bumps `relayApiSwitchGeneration` and calls
  `ResetRelayApiGateCache`); publication (`model/request_policy.go`) only
  publishes the snapshot and clears nothing. An off→on→off toggle with no
  request observing the enabled state leaves old deny entries valid for up to
  5 seconds. `ResetRelayApiGateCache` exists for tests and that first enabled
  request.

### Required regression tests

`middleware/relay_api_gate_test.go`:
`TestRelayApiGateDisabledRejectsBeforeAuthAndExemptsAdmin`,
`TestRelayApiGateDenyCacheSkipsRepeatedLookupForFiveSeconds`,
`TestRelayApiGateReEnableClearsCacheAndGrantsImmediateRecovery`,
`TestRelayApiGateEnabledIsSingleAtomicReadWithoutLookups`;
`model/request_policy_custom_rules_test.go`:
`TestRequestPolicyRelayApiSwitchOptions`,
`TestRefreshRequestPolicySnapshotPreservesRelayApiSwitch`;
`router/relay_router_test.go`, `router/plugin_router_test.go`;
`web/src/features/system-settings/request-policies/__tests__/settings.test.tsx`.

## 5. Wrong vs correct

Wrong: lock the channel row to serialize admission, keep a SQL `boot_id` row as
drain proof, poll every channel each second. Correct: Redis TTL ZSET is the
runtime authority, `EnsureChannelCapacityParticipant` is a lock-free
visibility insert, and admission resolves a fresh read-only snapshot per
request.

Wrong: queue tickets live for the full wait deadline, shutdown lets HTTP drain
first. Correct: 10s ticket lease renewed in batches, and
`ShutdownChannelWaiters` removes this node's tickets before `srv.Shutdown`.

Wrong: rate-limit everyone including admins, buffer every response, disable
CPU sampling with overload protection. Correct: server-side admin exemption
before any limiter, no non-flushing wrapper on streaming routes, and always-on
telemetry.

Wrong: add a snapshot field and wire only the PATCH path. Correct: wire all
four paths symmetrically and prove `refresh*Snapshot()` keeps non-default
values, and give the relay gate the same credential normalization as
`TokenAuth` across every external route group.

Cross-links: [node-coordination.md](./node-coordination.md),
[database-guidelines.md](./database-guidelines.md).
