# ClickHouse B7 — executable design and fault-test list

Status: **proposal, not implemented.** No ClickHouse chain code exists on this
branch. `VerifyAuditChain` reports `Supported = false` when the log database is
ClickHouse (`model/audit_chain.go`), and the existing ClickHouse audit writes are
unchanged. This document is the boundary evidence root asked for before any
delivery-semantics change.

## 1. Why the relational chain cannot simply be reused

| Fact | Where | Consequence |
|---|---|---|
| The relational append takes a checkpoint-row lock and inserts the business row in the same transaction (`AppendAuditChainEntry`). | `model/audit_log.go`, `model/audit_chain.go` | Order and uniqueness are guaranteed by the transaction. |
| ClickHouse has no multi-statement transaction and no unique constraint on `audit_logs`. | `WriteAuditLogEntry` ClickHouse branch | A replayed event writes a second row. Delivery is at-least-once, documented in the code. |
| The outbox already owns delivery with a lease and bounded backoff, and it never deletes rows. | `model/audit_outbox.go`, `model/audit_outbox_worker.go` | A retry re-delivers the same `event_id`. |
| The primary database is always relational (SQLite/MySQL/PostgreSQL). | `AGENTS.md` (database rules), `common/database.go` | A sequence can be minted there and replayed to the ClickHouse sink. |

So the chain position must be minted **before** delivery, in the primary database,
and the ClickHouse write must become idempotent per logical event.

## 2. Design

### 2.1 Reservation (primary database, inside the existing outbox transaction)

When an audit obligation is enqueued, the same primary transaction that writes the
outbox row also reserves the chain position:

1. `LockAuditChain(tx)` — the same checkpoint row the relational sink uses. One
   checkpoint, not a second one, so a deployment that switches sinks keeps one
   chain identity.
2. Probe `event_id` under that lock. A duplicate enqueue reserves nothing.
3. Compute `chain_generation = head.Generation`, `chain_seq = head.Seq + 1`,
   `chain_prev = head.Hash`, `chain_hash = HMAC(entry)`, then
   `AdvanceAuditChainHead(tx, head, seq, hash)`.
4. Store the reserved metadata on the outbox row.

Fields added to the outbox row (additive columns, all three primary databases):
`chain_generation BIGINT NOT NULL DEFAULT 0`, `chain_seq BIGINT NOT NULL DEFAULT 0`,
`chain_prev VARCHAR(64) NOT NULL DEFAULT ''`, `chain_hash VARCHAR(64) NOT NULL DEFAULT ''`.

The reservation is what makes replay safe: every retry of that outbox row carries
the same sequence and hash, so the sink can recognise a redelivery.

### 2.2 Delivery (ClickHouse sink)

The delivery passes the reserved columns through. Two options, in preference order:

- **A. Sink-side logical dedup (preferred).** Before inserting, delete-or-skip by
  `event_id`:
  `INSERT INTO audit_logs ... WHERE NOT EXISTS` is not available in ClickHouse, so
  either
  (a) `ALTER TABLE audit_logs DELETE WHERE event_id = ?` before insert — a
  mutation, asynchronous and expensive, or
  (b) `ReplacingMergeTree(created_at)` ordered by `(event_id)` — needs a DDL change
  and a `FINAL`-or-`GROUP BY` read path for exactness.
- **B. Verify-time dedup (no write change).** Keep the current insert-only write. A
  verifier groups rows by `event_id`, keeps the first by `(chain_seq, inserted_at)`
  and reports duplicates of the same reservation as `duplicate_delivery`, not as a
  break.

Option B changes no write behaviour and no delivery guarantee, so it is the honest
first step. Option A is what makes the stored table itself chain-clean, and it
changes current ClickHouse write behaviour, so it needs root approval.

### 2.3 Verification on ClickHouse

```
rows := SELECT chain_generation, chain_seq, chain_prev, chain_hash, event_id, ...
        FROM audit_logs
        WHERE chain_generation = head.Generation AND chain_seq > 0
        ORDER BY chain_seq ASC, event_id ASC
```

- Group by `chain_seq`. A sequence with more than one distinct `event_id` is a
  duplicate reservation conflict → `broken` (`duplicate_reservation`).
- The same `event_id` appearing more than once is a redelivery → not a break;
  count it in `DuplicateDeliveries`.
- A missing sequence **below** the anchor is `pending_delivery` when the outbox row
  exists and is still pending (unsent), and `missing_tail` when the outbox row is
  already acknowledged. This distinction is the whole point: a reserved-but-unsent
  event is a delivery gap, never tampering.
- A replayed row whose `chain_hash` differs from the reservation is `broken`.

### 2.4 What is provably true, and what is not

- Provable: the reservation order is total and gapless; a delivered row's content
  matches the hash the primary signed; a redelivery is recognised and not scored.
- Not provable: that every reserved event was delivered. ClickHouse cannot prove a
  negative, so the verifier reports `pending_delivery` from the outbox state rather
  than claiming completeness.
- `Verifiable` must be `true` only when every reserved sequence with a committed
  outbox row is present exactly once and hashes match. `PendingDelivery > 0` forces
  `Verifiable = false` with reason `pending_delivery`.

## 3. Fault-test list (all must exist before implementation is claimed)

Each case is deterministic and asserts observable state, not logs.

| # | Fault | Expected observation |
|---|---|---|
| 1 | Delivery succeeds twice (lost ack, reclaimed lease) | one logical event; `DuplicateDeliveries` counted; chain `Verifiable` unchanged |
| 2 | Delivery reserved but never delivered (outbox pending) | reason `pending_delivery`; `MissingFromSeq`/`MissingToSeq` name the gap; `Verifiable=false` |
| 3 | Reserved then outbox acknowledged but row lost | reason `missing_tail` (not `pending_delivery`) |
| 4 | Two reservations attempt the same seq (bug) | second commit fails on the checkpoint lock; no duplicate seq is ever minted |
| 5 | Redelivered row has a different hash than the reservation | `broken` at that seq, `FirstBrokenId` set |
| 6 | ClickHouse unavailable during reserve | reservation rolls back with the enqueue; no gap is created |
| 7 | Primary unavailable during reserve | enqueue fails; no outbox row and no reservation |
| 8 | Sink switch (relational → ClickHouse) mid-stream | one checkpoint row; no sequence restart; no false `missing_tail` |
| 9 | Whole tail deleted in ClickHouse | `missing_tail` vs `pending_delivery` decided by outbox state, asserted both ways |
| 10 | Secret rotated after reservation | `secret_changed`, never `verified`; delivered rows remain readable |
| 11 | Verifier reads while a delivery commits | the consistent-snapshot rule from the relational fix applies; a newer tail must not look removed |
| 12 | 20k+ reserved rows | scan cap → `Partial`, `Verifiable=false`, real range reported |

## 4. Rollout shape

1. Additive primary columns + reservation inside the enqueue transaction. No sink
   change: ClickHouse rows carry the reserved metadata but are still insert-only.
2. Verifier option B (verify-time dedup + `pending_delivery`). Read-only; no write
   behaviour change.
3. Only if root approves: ClickHouse sink dedup (option A) and its DDL/read-path
   change.

Rollback: step 1 and 2 add columns and a read path; reverting the code leaves the
columns unused. Step 3 needs a table-level decision, so it is a separate PR.

## 5. Open questions for root

1. Is `ReplacingMergeTree` acceptable for `audit_logs` on a fresh ClickHouse
   deployment, or must the table stay `MergeTree` (dedup only at verify time)?
2. Should a `pending_delivery` gap ever be reported to the UI as a warning line, or
   only in the API reason field?
3. Does the existing ClickHouse audit DDL own its own engine definition anywhere in
   this repo (so the change is additive), or does deployment create the table
   outside it?
