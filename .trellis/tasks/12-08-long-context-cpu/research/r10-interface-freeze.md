# R10 interface freeze v3 — 2026-12-12 (wAC:p1E)

Status: **WIP source, not delivered.** The primitives below exist in the worktree
and are source-reviewed, but nothing in this document is a committed or released
change until the slices land in a PR. Two slices are ready to hand off
independently of the rest:

- **Slice A — shared message scan + raw capture (R9 + R10):**
  `common/request_message_scan.go`, `common/request_content_raw.go`, the
  `BodySnapshotIdentity` additions in `common/body_storage.go`, the
  `common.SetBodyStorage` / `CleanupBodyStorage` hooks in `common/gin.go`, the
  `captureRequestContent` priming and `TokenID` contract in
  `common/request_content.go`, and the scan/raw regression tests appended to
  `common/body_storage_test.go`. R9 can consume this without importing `model`.
  **This slice owns no file under `model/`.**
- **Slice B — R10 store and binding:** `model/log_request_blob.go`,
  `model/log_request_session.go`, the additive `LogRequestDetail` columns,
  `getAuthorizedRequestContentRun`, and `model/log_request_session_test.go`.

Still WIP: async writer wiring, session HTTP reads, and the three-database
upgrade-twice run. This document is a design freeze, not a delivery record.

Worktree `E:/MyNewProjects/Temp/new-api-perf-rawlog-dedup-20261212`, branch
`perf/raw-log-session-dedup-20261212`, base `417b5e514`.

The R10 benchmark (`model/long_context_benchmark_test.go`) and the shared
`long-context-performance.yml` workflow are owned by root and are **not** part of
this slice set.

Ownership: **p1D owns the extractor package** (`msgscan`, frozen shapes); p1E
consumes it. **p1A owns the response-side hook** that calls
`BindRequestResponseID`. p14 owns findings, claims policy/idempotency results and
the UI; p1E supplies the fenced metadata primitives only.

Corrections applied in v3:
- The **primary database is always a relational engine** (SQLite, MySQL,
  PostgreSQL). Only the **log database** may be ClickHouse. No sentence below
  claims transactional or unique-constraint behaviour on ClickHouse, and every
  CAS/claim/sequence row lives in the primary database.
- A request whose prefix is unmatched **or ambiguous still gets a new, non-empty
  session id**, so a later turn of the same conversation can be inferred from it.
  `SessionID = ""` is never a permanent state for a captured request.
- Review claims use a **random token per claim**, 60 s TTL, 20 s renewal,
  database clock, and no resurrection of an expired token.
- Manager scope is **derived from the authorized surviving log/audit row**, never
  from the logged-in operator's id.
- The legacy `request_id` raw path is unchanged and remains the compatibility
  contract.
- Prefix inference selects candidates by the indexed `prefix_digest`, not by an
  arbitrary recency page; a result that fills the page limit is treated as
  ambiguous instead of picking a winner from a truncated view.
- `turn_seq` starts at **1**: the allocating row is inserted at sequence 0 so the
  first atomic `UPDATE` hands out turn 1.
- The request-content raw read authorizes from metadata only
  (`getAuthorizedRequestContentRun`), so a raw download does not reconstruct the
  whole payload just to decide it is allowed to stream it.
- ClickHouse upgrades run an idempotent `ADD COLUMN IF NOT EXISTS` set, because
  `CREATE TABLE IF NOT EXISTS` never adds columns to a table from an earlier
  build; running the migration twice must be a no-op.

---

## 1. Shared extractor (p1D owns; frozen)

```go
// github.com/QuantumNous/new-api/msgscan — standard library only.
type ContainerKind uint8
const (ContainerNone ContainerKind = iota; ContainerArray; ContainerString)
const MaxCanonicalBytes = 64 << 10

type Segment struct {
	Index, Start, End int
	Role              string
	RawSHA256         [32]byte
	CanonSHA256       [32]byte
	Canonical         bool
}
func (s Segment) Bytes(body []byte) []byte

type Scan struct {
	Container     string
	ContainerKind ContainerKind
	Start, End    int
	Segments      []Segment
}
func ScanMessages(body []byte) (Scan, error)
func ScanMessagesReaderAt(r io.ReaderAt, size int64) (Scan, error)
```

Semantics frozen by p1D: byte ranges cover the item value only (no leading or
trailing whitespace); a string container yields one segment covering the quoted
string with `Canonical=false`; the last duplicate top-level key wins (same as
gjson); duplicate keys inside the container each become their own segment; role
is `role`, else `type`, else empty, truncated to 32 bytes on a UTF-8 boundary;
scalars and strings are segments too; no sorting or merging; canonical hash only
for objects/arrays within 64 KiB that parse; both entry points share one streaming
scanner so results are byte-identical; invalid JSON returns
`Scan{ContainerNone, Start:0, End:len(body)}` with an error and the caller stores
the whole body as one chunk.

## 2. Capture (`common/request_content.go`, p1E)

No new capture switch, env var or option. The existing admin settings
(`log_setting.request_content_enabled`, `..._max_bytes`, `..._capacity_bytes`)
decide whether a body is captured, and retention keeps its meaning.

```go
type RequestContentRaw struct {
	Ref, RequestID          string
	UserID, TokenID         int
	CreatedAt               int64
	TotalBytes              int64
	SHA256                  string
	PrefixDigest            string
	Container               string
	Kind                    uint8
	Segments                []RequestContentSegment
	ExplicitSessionKey      string
	PreviousResponseID      string
	Source                  *RequestContentRawSource
}
type RequestContentSegment struct {
	Index       int
	Start, End  int
	Role        string
	RawSHA256   string
	CanonSHA256 string
	Canonical   bool
}
type RequestContentRawSource struct { Size int64; Reader io.ReadCloser }
func (s *RequestContentRawSource) Take() (io.ReadCloser, int64, bool)
func (s *RequestContentRawSource) Release()
```

`RequestContentSnapshot` also carries `TokenID`, set from the authenticated
`token_id` in `BeginRequestContentCapture` — before any body is read — so the
store never recovers or guesses a token identity. `RestoreRequestContent` keeps
the persisted `TokenID` and only falls back to the context value when it is
missing, because a task completion runs under a different request context.

Every segment carries `Role`, `Canonical` and its exact `Start`/`End` span, taken
directly from the shared `msgscan.Segment` values. The store therefore rebuilds
the ordered message list from the description alone: it does not re-scan the body
and does not have to guess which messages were canonicalized.

One lease per request, taken before any plugin or parameter override swaps the
body storage; a second `GetRequestBody` never re-captures. Memory storage shares
the immutable backing array; disk storage uses `NewReader` plus
`ScanMessagesReaderAt` and never `Bytes()`. Enqueue rejection, queue full,
shutdown and panic paths each release the lease exactly once and record a drop
marker.

### 2a. Shared message scan — the one R9/R10 crossing point

The R9 relay conversion and R10 raw store both need the same message spans. They
share **one** scan through `common`, so neither may scan the request again and
neither depends on the other's package.

```go
// common/request_message_scan.go — R9 imports only this.
func GetRequestMessageScan(c *gin.Context, body []byte) (msgscan.Scan, error)

// common/body_storage.go — implemented by every BodyStorage.
type BodySnapshotIdentity interface { SnapshotID() uint64 }
```

Contract:

- `body == nil` scans the request body storage: a memory body in place, a disk
  body through `NewReader` + `ScanMessagesReaderAt`. `Bytes()` is never used on a
  disk body.
- `body != nil` scans exactly those bytes. The cache is reused only when the same
  buffer is passed again.
- **A nil body names the storage installed now.** The cache hit test compares that
  storage's `SnapshotID`, so a cached scan of a different storage is stale even
  when both are storage-backed.
- **Passing the installed storage's own backing array reuses the storage entry.**
  It is the same bytes, so it is not scanned a second time under a second
  identity.
- **A body that cannot be read randomly is refused**, never materialized:
  `scanBodyStorage` requires `io.ReaderAt` and returns
  `errMessageScanSource` otherwise. Streaming a multi-megabyte body into memory to
  answer a span query is the cost this path exists to avoid.
- The cache is keyed by storage identity — `SnapshotID()`, assigned at
  construction — never by a content digest. Deciding whether to reuse a scan must
  not cost the pass the cache exists to avoid.
- A replacement storage is a different storage and therefore a different id, so
  `common.SetBodyStorage` drops the cached scan. `common.CleanupBodyStorage`
  drops it and releases the raw lease.
- `captureRequestContent` primes the scan once, and only after the JSON
  projection was actually kept, so a rejected body pays for no scan.

R9 must not import `model`, and R10 must not import relay packages. The scan is
the only shared value, and it is produced by `msgscan`, which both sides already
depend on.

## 3. Store (`model/log_request_blob.go`, p1E) — RELEASED

Content lives in the **log** database. Sequence, response map, pending response
map and review cursor live in the **primary** database (relational only).

| Table | DB | Purpose |
| --- | --- | --- |
| `log_request_blobs` | log | one physical chunk per distinct byte string; `last_seen_at` refreshed lazily |
| `log_request_manifests` | log | ordered byte-splice manifest + literal buffer |
| `log_request_chunk_refs` | log | append-only manifest→chunk links |
| `log_request_sessions` | primary | the only turn-sequence allocator |
| `log_request_response_refs` | primary | response id → session/turn |
| `log_request_pending_response_refs` | primary | response id that arrived before its manifest |
| `log_request_review_cursors` | primary | p14 review position, claim token, operation id |

Every literal byte has one explicit source: the manifest's own
`Literals` buffer plus `(Off, Len)`. Nothing is re-derived from a decode.

```go
type ManifestItem struct {
	Kind string `json:"k"`           // "c" chunk, "l" literal
	Hash string `json:"h,omitempty"` // chunk hash
	Src  string `json:"s,omitempty"` // "literals"
	Off  int64  `json:"o,omitempty"`
	Len  int    `json:"n"`
}
```

Validated on write and read: `Σ n == TotalBytes`; chunk `Len == blob.RawBytes`;
literal `Off+Len <= len(Literals)`; items contiguous in body order; and
`sha256(concat) == BodySHA256`. Interstitial bytes are capped at 256 KiB; a body
with more is stored as one whole-body chunk, so a manifest never holds a
multi-megabyte copy. Reconstruction streams item by item through a bounded
buffer and verifies the digest, so a 2.5 MB reconstruct never holds two copies
and a damaged store fails instead of returning plausible bytes.

Chunk GC requires no surviving `log_request_chunk_refs` row, `last_seen_at`
older than a one-day grace window, and no pending writer; it rechecks the
reference set in the deleting statement. On ClickHouse the reference recheck runs
immediately before a synchronous `mutations_sync = 1` delete, because an
asynchronous mutation can still be in flight when a new manifest links the hash
again. No hot `ref_count` column is ever locked on the write path. Deleting an
old turn therefore never removes a chunk a newer turn still needs.

Capacity is the sum of three physical groups, each charged once:

- legacy `log_request_details.captured_bytes` for `storage_version = 0` rows;
- `log_request_manifests.stored_bytes` — a manifest's own literals plus items;
- `log_request_blobs.stored_bytes` — every distinct chunk, including a chunk
  still inside its orphan grace window, because it still occupies space.

A manifest's `stored_bytes` does **not** include its chunks; charging only
manifests would report the small splice metadata and miss the payload entirely.

`LogRequestDetail` gains `token_id`, `session_id`, `turn`, `storage_version`,
`body_sha256`. Version 1 rows keep `Payload`; version 2 rows leave it empty and
reconstruct from the manifest. The existing `request_id`/ref API and the
JSON-object response shape are unchanged.

## 4. Session binding (`model/log_request_session.go`, p1E) — RELEASED

Resolution order at write time (async writer, never the request path):

1. **Explicit session key** — top-level `prompt_cache_key`, else header
   `X-Session-Id` / `Session-Id` / `X-Session-ID`. Bound value is
   `sha256("request-session:v1", user_id, token_id, "key:"+explicit)`. This branch
   is exclusive: the prefix fallback never runs, so an explicit id cannot be
   misjoined, and two tenants using the same key never share a session.
2. **`previous_response_id`** — resolved through `log_request_response_refs` to an
   existing `(user_id, token_id, session_id, turn)` of the same tenant; the
   request appends as the next turn. A miss (unknown, foreign, expired, retired)
   is ignored and the id is never used as a session name.
3. **Prefix inference**, only when neither above decided. Candidates are sessions
   of the same `(user_id, token_id)` whose ordered chunk hashes are a strict
   proper prefix. Order by prefix length descending, then `turn_seq` descending.
   Bind only when the single longest candidate is unique. Two or more candidates
   at that length are ambiguous: **do not stitch** — start a new session.
4. **Unmatched or ambiguous requests still receive a new non-empty session id**,
   so the next turn of that conversation can be inferred from it later.
5. **Retries**: the same `request_id` resolves to the turn already recorded for
   it and reuses `turn`/`turn_seq`; never a second turn.
6. `turn_seq` is allocated by one `INSERT … ON CONFLICT DO NOTHING` + one
   `UPDATE turn_seq = turn_seq + 1` + one `SELECT` in a single primary-database
   transaction — never `MAX()+1`, never a shared read-modify-write window. Every
   read filters `user_id + token_id + session_id`; no query selects by
   `session_id` alone.

`request_id` byte-exact storage is independent of all of the above: every
captured request is readable through its ref regardless of how it was bound.

### 4.1 Response hook (p1A owns the call site)

```go
// model/log_request_session.go
func BindRequestResponseID(ctx context.Context, requestID string, userID, tokenID int, responseID string) error
```

Called once after the upstream response id is known, from the Responses JSON,
SSE and WebSocket paths. It resolves the tenant from the caller (not from the
body) and:

- if the manifest already exists, writes `log_request_response_refs` directly;
- if the async writer has not stored the manifest yet, writes
  `log_request_pending_response_refs` **keyed by the server-generated capture
  ref** (not `request_id`, which is not unique and can name another attempt) with
  the tenant, so the association is **delayed, never dropped**;
- the writer calls `consumeRequestPendingResponse` right after the manifest
  commit, and `RecoverPendingRequestResponseIDs` sweeps any row whose manifest
  appeared while the process was restarting. Recovery looks the manifest up by
  that same ref and verifies `request_id`/`user_id`/`token_id` before binding; a
  mismatched row is dropped instead of repaired by guessing.

A stale pending row for a request that was never captured expires with normal
retention; it never creates a binding.

## 5. Review cursor, claim and renew (p1E primitives; p14 policy) — RELEASED

```go
type LogRequestReviewCursor struct {
	SessionID, Consumer          string // primary key
	UserID, TokenID              int
	OperationID                  string // stable, excludes the claim token
	TurnSeq                      int64
	Turn, MessageIndex           int
	MessageHash                  string
	ClaimToken                   string // random per claim
	ClaimUntil                   int64  // absolute, database clock
	UpdatedAt                    int64
}

type RequestReviewClaim struct {
	SessionID, Consumer string
	UserID, TokenID     int
	TurnSeq             int64
	Turn                int
	MessageIndex        int
	MessageHash         string
	FromTurnSeq         int64
}
type RequestReviewLease struct {
	OperationID, SessionID, Consumer, Token string
	UserID, TokenID                         int
	TurnSeq, Turn                           int64 // Turn is int
	ExpiresAt                               int64
}
type RequestReviewPosition struct {
	TurnSeq      int64
	Turn         int
	MessageIndex int
	MessageHash  string
}

func ClaimRequestReview(ctx context.Context, claim RequestReviewClaim) (RequestReviewLease, bool, error)
func RenewRequestReview(ctx context.Context, lease RequestReviewLease) (bool, error)
func AdvanceRequestReview(ctx context.Context, lease RequestReviewLease, next RequestReviewPosition) (bool, error)
func ReleaseRequestReview(ctx context.Context, lease RequestReviewLease) error
func GetRequestReviewCursor(ctx context.Context, sessionID, consumer string) (*LogRequestReviewCursor, error)
func RequestReviewOperationID(consumer string, userID, tokenID int, sessionID string, fromTurnSeq, toTurnSeq int64, lastMessageIndex int) string
```

Policy as ruled by p14 and implemented here:

- `Consumer` is the stable plugin instance id plus a bounded policy revision.
- Every claim generates a **new random token**; TTL 60 s, renewal every 20 s.
- All time comparisons use the **database clock** (`requestContentDBTime`), so a
  node with a skewed clock cannot steal or extend a claim.
- `RenewRequestReview` and `AdvanceRequestReview` require the exact token **and**
  an unexpired claim; an expired token can never be renewed or revived.
- `ClaimRequestReview` runs in one primary-database transaction and can be
  composed with p15's short transaction. The composable surface is the explicit
  `Tx` variants, which take the caller's `*gorm.DB` and never open their own
  transaction:

  ```go
  func ClaimRequestReviewTx(tx *gorm.DB, claim RequestReviewClaim) (RequestReviewLease, bool, error)
  func RenewRequestReviewTx(tx *gorm.DB, fence RequestReviewFence) (bool, error)
  func AdvanceRequestReviewTx(tx *gorm.DB, fence RequestReviewFence, next RequestReviewPosition) (bool, error)
  func requestContentDBTimeTx(tx *gorm.DB) (int64, error)          // unexported clock read
  func (l RequestReviewLease) Fence() RequestReviewFence           // lease -> fenced identity
  ```

  The `context.Context` forms are the same primitives in their own short
  transaction, for callers that do not already hold one. A caller composes by
  opening the transaction itself and calling the `Tx` variants inside it, so the
  result write and the cursor advance share one fence. This is a fenced metadata
  primitive; it does **not** claim exactly-once model invocation.
- Result idempotency and operation-result lookup belong to p15: a recovered
  worker first checks whether the same `OperationID` already produced a result
  and skips re-review, re-scoring and re-banning.
- A worker that loses its claim cancels the host call and writes no result,
  score, ban or cursor movement.

## 6. Findings (p14 owns; p1E only leaves the hook)

R10 exposes an **empty, optional `findings` array** per turn. It stores nothing:
p14 derives entries from the existing audit request-plugin records and adds an
additive `review:{operation_id, source, session_id, turn_seq, message_indices,
verdict, category, suspicion_delta, self_contained, coverage}` object plus
`event_id` and `request_id`. No finding text, model output or secret is copied
into R10, and nothing is projected into the public `RequestPluginRecord`.

## 7. HTTP / Go read contract for p14

Authorization is server-side. Reads require admin plus `authz.LogRead`. For a
manager reading another user's audit row, the target `user_id`/`token_id` is
derived from the **already authorized surviving log or audit row** that produced
the ref — never from the logged-in operator's id. An arbitrary query-supplied
scope is rejected, and `0` means "no scope" is never accepted: the handler
resolves the target scope from the record, then applies the existing manager
scope semantics (`LogUserScopeAll` / `Self` / `Others`).

### 7.1 Legacy, unchanged

`GET /api/log/request/:ref` — same response shape, `payload` is the parsed JSON
object, plus the additive fields listed in §3. Existing viewer and tests must not
change.

### 7.2 New: byte-exact reader

`GET /api/log/request/:ref/raw` — original bytes, `Content-Length`,
`X-Content-SHA256`, `Cache-Control: no-store`, streamed.

```go
func OpenLogRequestRaw(ctx context.Context, ref string) (io.ReadCloser, int64, string, error)
func WriteLogRequestRaw(ctx context.Context, ref string, w io.Writer) (int64, string, error)
```

Same surviving-link and retirement checks; a digest mismatch surfaces as a
storage error, never a clean EOF.

### 7.3 New: read by the real `request_id`

`GET /api/log/request-id/:request_id` — the newest manifest of that request within
the authorized scope.

```go
func GetLogRequestDetailByRequestID(ctx context.Context, requestID string, userID int) (*LogRequestDetail, error)
```

`userID` is required and server-derived; zero or negative returns
`gorm.ErrRecordNotFound` instead of an unscoped query; `request_id` is matched
exactly even on a case-insensitive collation.

### 7.4 Ordered session window

`GET /api/log/session/:session_id?direction=back|forward&limit=1..100&cursor=&context=0..50`

- `back` (default) newest first for the viewer; `forward` oldest first for the
  review worker. `cursor` is opaque and encodes `{session_id, turn_seq, turn}`.
- `context` defaults to 0 and is capped at 50; only with `forward`, it returns
  that many preceding turns as **metadata and hashes only**. C2 selects 8 and
  calls `GetRequestTurn` when it needs a body.
- Response: `turns[{turn, turn_seq, request_id, ref, created_at, status,
  total_bytes, body_sha256, messages[{index, role, raw_sha256, canon_sha256,
  bytes, reused}], findings[]}]`, `next_cursor`, `has_more`, `context.turns[]`.
- A dropped capture reports `status:"dropped"` with `total_bytes` and no
  messages. Every read filters `user_id + token_id + session_id`.

### 7.5 One turn

`GET /api/log/session/:session_id/turn/:turn` — same shape plus `turn`,
`turn_seq`.

### 7.6 Go surface

```go
type SessionReadOptions struct {
	UserID, TokenID int // required, derived server-side
	Direction       string
	AfterTurnSeq    int64
	BeforeTurnSeq   int64
	Limit           int
	ContextTurns    int
}
func ReadRequestSession(ctx context.Context, sessionID string, opts SessionReadOptions) (*SessionWindow, error)
func GetRequestTurn(ctx context.Context, sessionID string, turn, userID, tokenID int) (*LogRequestDetail, error)
```

## 8. Tests (consolidated)

Two files plus one exception, no per-layer duplication:

- `model/log_format_test.go` (extend): manifest invariants and byte-exact
  reconstruction (spaced/compact, key order, escapes, duplicate keys, unknown
  members, non-array `messages`, string container), session sequence uniqueness
  under concurrency, binding matrix (explicit isolation, response-id resolution
  and tenant miss, pending-response race, unique-longest prefix, equal-length
  ambiguity, fork/rewrite, retry reuse, interleaved same-prefix sessions,
  cross-tenant), chunk GC when an older turn was deleted but a newer one needs
  it, capacity counted once, fresh/upgrade/twice startup on SQLite, MySQL,
  PostgreSQL and the independent log database.
- `common/body_storage_test.go` (extend): one capture, lease ownership, exactly
  one release on reject/full/shutdown, memory zero-copy, disk never `Bytes()`.
- `controller/log_export_test.go` (extend): session/raw/request-id endpoints,
  manager scope derived from the record, cursor and 404 behaviour.

## 9. Open items

1. p1A: wire `BindRequestResponseID` into the Responses JSON/SSE/WS response paths
   (signature in §4.1).
2. p15: implement operation-result idempotency on top of
   `ClaimRequestReview`/`AdvanceRequestReview` inside its own short transaction.
3. p14: findings JSON and coverage policy (§6); R10 only leaves the hook.
4. ClickHouse chunk-ref deletion cost; if a synchronous mutation per reclaim is
   slow, refs stay `CreatedAt`-fenced rows and GC uses `NOT EXISTS` only.
