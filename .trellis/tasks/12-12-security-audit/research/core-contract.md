# Security audit core — frozen public contract v2

Consumers: p16 (list/clear/export/retention), p17 (event queries), p18 (UI).
Owner: core slice (`feat/security-audit-core-20261212`). Do not rely on anything
not listed here.

## Storage rules

- No second audit store and no second copy of request bodies. Business audit
  rows live only in the existing `audit_logs` table in the log database.
- The chain checkpoint is a reserved row **inside `audit_logs`**, identified by
  `EventId == AuditChainCheckpointEventId` (non-empty constant). Its
  `Category == AuditChainCheckpointCategory` and its business-action column is
  empty. Consumers exclude it by that constant, never by action text or by
  category alone.
- Additive columns on `audit_logs` (SQLite / MySQL / PostgreSQL, fresh and
  upgrade, and the ClickHouse DDL):
  - `latency_ms` BIGINT NOT NULL DEFAULT 0
  - `credential_masked` VARCHAR(128) NOT NULL DEFAULT ''
  - `actor_email` VARCHAR(255) NOT NULL DEFAULT ''
  - `chain_generation` BIGINT NOT NULL DEFAULT 0
  - `chain_seq` BIGINT NOT NULL DEFAULT 0
  - `chain_prev` VARCHAR(64) NOT NULL DEFAULT ''
  - `chain_hash` VARCHAR(64) NOT NULL DEFAULT ''
- `chain_*` is meaningful only on relational log databases. Rows written before
  B7 keep `chain_generation = 0`, `chain_seq = 0` (legacy baseline).

## Constants

```go
const AuditChainCheckpointEventId = "audit.chain.checkpoint"
const AuditChainCheckpointCategory = "internal"
```

## Exported API

```go
// LockAuditChain takes the checkpoint row lock inside tx and returns the head.
// It lazily bootstraps the checkpoint row on first use, absorbing concurrent
// creation through the unique event_id index.
func LockAuditChain(tx *gorm.DB) (*AuditChainHead, error)

// AdvanceAuditChainHead moves the head to seq/hash on the caller's transaction.
func AdvanceAuditChainHead(tx *gorm.DB, head *AuditChainHead, seq int64, hash string) error

// SealAuditChainGeneration closes the current generation. The new generation
// starts at sequence 0 with an empty hash, and the sealed head (hash, last
// sequence, timestamp, reason) is retained on the checkpoint row as evidence.
func SealAuditChainGeneration(tx *gorm.DB, head *AuditChainHead, reason string) error

// VerifyAuditChain walks the retained chain in append order.
func VerifyAuditChain(ctx context.Context) (AuditChainVerification, error)

// SealAuditChainOperator describes who sealed a generation, for tombstone
// rendering. It is optional; an empty operator records "system".
type SealAuditChainOptions struct {
    OperatorUserId   int
    OperatorUsername string
    Reason           string
}
```

`AuditChainHead` fields: `Generation int64`, `Seq int64`, `Hash string`,
`SecretFingerprint string`, `SealedHash string`, `SealedSeq int64`,
`SealedAt int64`, `SealReason string`.

`AuditChainVerification` fields:

| Field | Meaning |
|---|---|
| `Supported` | false on ClickHouse and on a log database without the chain columns |
| `Verifiable` | true only when every retained row verified and no gap is detectable |
| `Partial` | true when the scan limit stopped before the end of the retained range |
| `Reason` | `""`, `legacy_prefix`, `partial_scan`, `unstable_secret`, `secret_changed`, `broken_row`, `missing_tail`, `unsupported`, `pending_delivery`, `unsealed` |
| `Generation` | checkpoint generation |
| `AnchorSeq`, `AnchorHash` | checkpoint head: the most recent hash the server itself signed |
| `RetainedFromSeq`, `RetainedToSeq` | real retained sequence range of the current generation |
| `VerifiedRows` | rows actually verified in this call |
| `LegacyRows` | rows with `chain_seq = 0` |
| `FirstBrokenSeq` | first sequence whose recomputed hash mismatches |
| `MissingToSeq` | non-zero when the anchor is beyond the retained tail (whole-tail removal) |
| `HasUnsealedPrefix` | a generation-0 (pre-B7) prefix exists |

`RetainedFromSeq`/`RetainedToSeq` are computed from the table, never from the
scan limit. `Partial` marks a limited scan; it must never be reported as a
verified end-to-end result.

## Append semantics

1. Order is the sink append order, never `created_at` and never the outbox
   `created_at` / `next_attempt_at`. Delivery retries reuse the reserved
   sequence and hash.
2. One append = one transaction on the log database: lock the checkpoint row,
   compute `chain_seq = head.Seq + 1` and `chain_prev = head.Hash`, insert the
   business row, advance the head.
3. A redelivered `event_id` is a no-op: the existing row wins and the head does
   not move.
4. Signing normalizes JSON recursively (raw messages are decoded, numbers keep
   their precision, object keys are sorted) before HMAC-SHA256, so MySQL JSON
   round-trips and ClickHouse text storage do not create false mismatches.

## Secret key

- Key = `common.CryptoSecret`. `common.CryptoSecretStable` is true only when
  `CRYPTO_SECRET` or `SESSION_SECRET` was explicitly configured.
- Unstable key → `Verifiable = false`, `Reason = "unstable_secret"`. The chain
  never swaps keys silently and never reports `verified` for an unstable key.
- A different stable secret than the one recorded on the checkpoint →
  `Reason = "secret_changed"`, and the UI must say the anchor was signed with a
  different secret, not that rows were tampered with.

## Clear / retention (p16)

Clear, root only, single transaction on the log database:

1. `LockAuditChain(tx)`.
2. Capture the count and the retained sequence/date range before deleting.
3. Delete every business audit row, keeping the checkpoint row.
4. `SealAuditChainGeneration(tx, head, "clear")`.
5. Insert the tombstone as a normal chained row in the **new** generation
   ("audit cleared by X, N rows, range").
6. Commit. A tombstone is never part of the deleted set and must never be
   removed by a later clear without a new tombstone replacing it in the same
   transaction.

Retention (B6) removes a prefix only:

1. `LockAuditChain(tx)`, then delete rows with `chain_seq <= cutoff` of the
   current generation.
2. The checkpoint keeps `RetainedFromSeq` implicitly (it is the new minimum) and
   keeps the sealed/anchor evidence. The remaining suffix is **not** re-signed
   and **not** recomputed.
3. `VerifyAuditChain` then reports `RetainedFromSeq` above 1 and stays
   `Verifiable`; a deleted prefix is a retention fact, not a break.

## ClickHouse

Not part of the verified chain in this slice. Keep existing ClickHouse audit
writes and add the columns to the DDL. `VerifyAuditChain` reports
`Supported = false` there. The planned approach is unchanged-behaviour reuse of
the primary outbox's immutable chain metadata with a reservation taken from the
existing options internal head, replaying the reserved sequence/hash, and
logical-event dedup on the ClickHouse sink. Reserved-but-not-delivered rows are
reported as `pending_delivery` (a delivery gap), never as tampering. If that
requires changing current ClickHouse audit behaviour, it goes to root as a
proposal with boundary evidence before implementation.
