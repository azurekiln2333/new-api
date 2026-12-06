# Durable usage statistics foundation

## 1. Scope / Trigger

Use this contract when recording finalized usage facts or projecting them in the
primary database. `usage_events`, `usage_hours`, `usage_channels` and
`usage_channel_models` are additive primary-only tables. This foundation has no
source hooks, readers, scheduler, backfill, cleanup or operational activation.

## 2. Signatures

```go
PrepareUsageEvent(ctx context.Context, input UsageEventInput, initialState UsageEventSourceState) (UsageEventReceipt, error)
PrepareUsageEventTx(tx *gorm.DB, input UsageEventInput, initialState UsageEventSourceState) (UsageEventReceipt, error)
ConfirmUsageEvent(ctx context.Context, receipt UsageEventReceipt, outcome UsageEventOutcome) error
ConfirmUsageEventTx(tx *gorm.DB, receipt UsageEventReceipt, outcome UsageEventOutcome) error
ApplyUsageEvent(ctx context.Context, receipt UsageEventReceipt) error
ApplyUsageEventTx(tx *gorm.DB, receipt UsageEventReceipt) error
RecoverUsageEventProjections(ctx context.Context, limit int) (int, error)
```

`UsageEventOutcome` contains `State` and `EvidenceRef`. The receipt binds canonical
event identity and immutable payload digest. Tx variants use the supplied
transaction throughout; callers own its commit/rollback.

## 3. Contracts

The input is already finalized: stable source identity, event second, historical
filter dimensions, numeric facts, semantic/knownness bits and projection
eligibility. Request ID alone is not an event key. Unknown values differ from
known zero/empty values. Bodies, prompts, credentials and arbitrary metadata do
not belong here. Stored epoch/generation fields are immutable dimensions, not an
implemented lifecycle or a completeness proof.

Prepare accepts pending or ready source disposition and compares the complete
stored identity/payload after insert-or-observe. Replaying Prepare cannot promote
an existing source state. Confirm records only explicit source-owner outcomes;
projection retry cannot infer that billing or a source operation committed.

Apply locks event, channel, channel/model and hourly projections in that order.
Eligible projection increments and the applied-version marker commit atomically;
all additions are checked. Gross consume counts/quota do not decrease for refund
events. Preserve raw prompt/completion and separately derived ranking/cache/input
semantics. Discard attempted-insert IDs before authoritative projection reads.

Recovery selects at most 100 due ready/unapplied rows, invokes Apply and records
bounded retry delay with fixed failure categories. Its returned count means
successful Apply calls, not global coverage. It never resolves pending/unknown
source outcomes or replays wallet/token effects.

## 4. Validation & Error Matrix

Any error returned by a Tx variant requires the caller to roll back the entire
supplied transaction; the caller must never commit a partial attempt. Non-Tx
wrappers own their transaction and roll it back on error. The rollback guarantees
below depend on this caller contract.

| Condition | Result |
| --- | --- |
| Same canonical identity and finalized payload | Idempotent receipt/replay |
| Supplied event key disagrees with identity | Identity conflict |
| Same event identity with changed payload | Payload conflict |
| Apply before source ready | Not-ready error; no projection writes |
| Confirm conflicts with recorded outcome | State conflict |
| Counter overflow or dimension mismatch | Whole transaction rolls back |
| Failure before final projection or marker | No partial committed totals |
| Projection retry after successful apply | No double increment |

## 5. Good / Base / Bad Cases

Good: retain an occurrence ID across retries and confirm from authoritative
source evidence. Base: Prepare a finalized ready fact and Apply it once or many
times with identical totals. Bad: reconstruct event identity from RequestID,
promote pending facts during recovery, or treat missing history as verified zero.

## 6. Tests Required

`TestUsageEventFoundationDatabaseMatrix` covers immutable replay/conflict,
source outcomes, projection failure rollback, overflow, token semantics,
concurrency and caller transaction rollback on real SQLite/MySQL/PostgreSQL.
`TestUsageEventInputBoundsAndIdentity` protects canonical identity/bounds.
The schema-stability test protects fresh/repeated migration, preserved legacy
rows and index order. Select it through the dialect subtests:

```sh
go test -p 1 -count=1 -v ./model -run '^TestMigrationSchemaStability$/^(sqlite|mysql|postgres)$/^usage_statistics_foundation$'
```

The hosted released probe must also migrate the actual released schema twice.
Record exact SHA/engine evidence; source acceptance is not database compatibility
or retention readiness.

## 7. Wrong vs Correct

Wrong: interpret a successful AutoMigrate or an empty retry page as complete
statistics, then delete logs. Correct: keep source integration, legacy overlap,
reader parity, verified row coverage and cleanup gates separate. Durability starts
after finalized Prepare commits; missing pre-Prepare evidence remains unknown.
