# Channel coordination and publication

## 1. Scope / trigger

Apply when changing Redis channel admission, queue retries, or cross-node channel
cache publication. A lost response may follow a committed Redis mutation.

## 2. Signatures

- `model.ReloadChannelCache(ctx context.Context) error` publishes a complete
  routing snapshot or the bound-user index on nodes without routing cache.
- The channel sync callback returns that error before a master scans plugins.
- Admission and queue operations use the existing bounded admission timeout.

## 3. Contracts

Registration replay with the same ticket preserves its original deadline and
FIFO position. Grant replay uses a short-lived owner-bound receipt, returning a
grant only while its original slot and optional probe remain owned and live.
Replay never renews a lease or resurrects an expired grant. Cancellation and
ambiguous-result cleanup remove only that attempt's owner and receipt.

A failed database load, allocation projection, ability load, or stale generation
leaves the published snapshot intact and returns an error. Sync does not advance
its applied revision until publication succeeds; recovery retries the same
revision. Cache-disabled followers still refresh user bindings. Only masters
scan scheduled plugins after successful publication.

## 4. Validation and error matrix

| Condition | Required behavior |
| --- | --- |
| Redis executes a mutation but reply is lost | Same-owner replay stays idempotent |
| Receipt's slot or probe has expired | Do not reconstruct or extend the grant |
| Registration repeats | Preserve queue order and original deadline |
| Channel load fails or is superseded | Keep old snapshot and unapplied revision |
| Failure recovers without another topic bump | Publish, then acknowledge pending revision |

## 5. Good / base / bad cases

Good: a socket EOF after a granted Lua script replays the same live reservation.
Base: an ordinary request acquires and releases its own slot.
Bad: replaying registration extends a deadline, or a failed cache reload reports
success and permanently skips the pending channel update.

## 6. Tests required

Use real Redis for `TestChannelCapacityRedis`,
`TestChannelCapacityCoordinationDiagnostics` and `TestChannelWaitRedis`, including
the socket EOF fixture and owner-specific cleanup. Run the existing admission and
waiting race selector. Run
`TestNodeSyncChannelReloadFailureKeepsRevisionUntilPublication` with
`TEST_TASK_DB_DIALECT=sqlite|mysql|postgres`; each top-level test must pass without
skips. Retain existing three-database cache/bound-index stale snapshot tests.

## 7. Wrong vs correct

Wrong: disabling Redis errors or claiming a cache attempt proves synchronization.
Correct: keep admission fail-closed, classify safe diagnostic stages, preserve
owner identity across retries, and acknowledge only completed publication.

## Capacity participant transaction ordering

### 1. Scope / trigger

Participant admission and allocation changes must serialize before reading their
shared policy snapshot, including SQLite connections using deferred transactions.

### 2. Signatures

`UpdateChannelCapacityParticipant(ctx, channelID, bootID, active, forceDrain,
databases ...*gorm.DB) (ChannelCapacityPolicyState, error)` uses the supplied
database when present, otherwise the primary database.

### 3. Contracts

Before any SQLite snapshot read, reserve the transaction writer with the existing
GORM no-row update: `tx.Model(&Channel{}).Where("1 = 0").UpdateColumn("id",
gorm.Expr("id"))`. It changes no channel data. Then retain the owning-channel
`lockForUpdate` read and allocation, policy and participant checks on the same tx.
MySQL/PostgreSQL retain their channel row lock before dependent reads.

Keep context/error propagation, durable drain proof, generation and retirement
semantics. Grant no owner before transaction success. Configuration transactions
must not acquire the process policy mutex after taking their database lock.

### 4. Validation and error matrix

| Event | Required behavior |
| --- | --- |
| Concurrent allocation mutation | Read the current snapshot after lock acquisition |
| Queued diagnostic credential/revision changes | Reject stale allocation; dispatch zero requests |
| Writer acquisition or SQL fails | Preserve fail-closed error and transaction rollback |
| Context expires | Propagate cancellation without an owner leak |

### 5. Good / base / bad cases

Good: writer reservation precedes the policy SELECT. Base: MySQL/PostgreSQL keep
their original row-lock order. Bad: SELECT first, then upgrade a SQLite read
transaction while another writer waits to commit.

### 6. Tests required

Run `TestChannelDiagnosticReadmissionUsesCurrentCapAndPolicy` and the existing
capacity/drain/race selectors on real SQLite, MySQL and PostgreSQL. Preserve the
exact stale-revision result, zero upstream dispatch and zero final live leases.
Do not replace those assertions with generic coordination errors or serialize
the fixture to conceal the competing production transactions.

### 7. Wrong vs correct

Wrong: add retries or reclassify SQLITE_BUSY as stale allocation. Correct: acquire
the writer before establishing the snapshot, then apply the original guards.
