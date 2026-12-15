# Remaining log-table readers — read-only verification

Status: read-only source audit. No edits, no build/test/format, no Git writes.
Audited checkout: `feat/upstream-response-controls-20261202` at local HEAD `5ce0fd506`
(worktree carries unrelated uncommitted PR23 peer edits; this file is the only output).
Task status at audit time: `completed`, source `b9818bb2c5`, PR19.

## Bottom line

**No business statistic or card reads the `logs` table.** Every requested surface —
channel card, channel detail, model usage, dashboard, flow, rankings, usage-log
summary — now aggregates durable primary statistics. The only remaining `logs`
reads are: (1) retained-row lists/counts/exports, (2) cleanup progress counts,
(3) request-content authorization, (4) the import verifier and the coverage
proof that gates lineage installation. Those are correct-by-design log reads.

The single open gap is not a log-reader gap; it is a **coverage-contract gap**
described in §6.

## 1. Durable source of record

| Component | Path | Role |
| --- | --- | --- |
| Immutable fact | `model/usage_event.go` | `UsageEvent`; one row per consume/refund event, primary DB |
| Projection | `usage_hours`, `usage_legacy_hours`, `usage_legacy_acknowledgements` | hour rollups + baseline ownership counters |
| Reader API | `model/usage_event_read.go` | `usageFactQuery`, `readUsageFactTotals`, `SumUsageEventQuota`, `SumUsageEventTokens`, `ReadUsageEventRates`, `readUsageChannels`, `readUsageDashboard`, `readLegacyUsageDashboard` |
| Lineage / activation | `model/usage_event_coverage.go:482,514,599` | `GetUsageReadLineage`, `GetUsageStatisticsCoverage`, `InstallUsageReadLineage` |
| Live capture | `model/usage_source.go` | prepare/confirm source reports bound to log publication |
| Backfill | `model/usage_event_backfill.go` | bounded, resumable, idempotent |
| Retention proof | `model/usage_event_retention.go` | advisory verifier for retained rows |

Reader composition (`usage_event_read.go:363-535`), three `UNION ALL` parts over
the **primary** `DB` only:

1. `legacy` — `DB.Model(&QuotaData{})` bounded by `lineage.LegacyQuotaDataMaxID` (`:419-424`)
2. `hours` — `usage_hours AS h` LEFT JOIN `usage_legacy_hours`, fenced by
   `projection_version/source_namespace/collection_epoch`, re-checked for
   `ownership_invalid` (`:428-451`)
3. `tail` — `DB.Model(&UsageEvent{})` where `source_state = ready AND applied_version = 0`
   with `eligibility & UsageEventProjectHours`, `LIMIT usageReadPendingLimit + 1` (`:455-457`)

Unknown-dimension widening is bounded per filtered dimension (`:469-483`).
Unknown required measures return `ErrUsageStatisticsNotReady` (`:515-517`);
negative or overflowed sums return `ErrUsageEventOverflow` (`:518-520`).

## 2. Channel card and channel detail

| Surface | Endpoint | Controller | Reader | Source |
| --- | --- | --- | --- | --- |
| Channel card | `GET /api/channel/usage?ids=` | `controller/channel_usage.go:19,36` | `model.GetChannelUsages` `model/channel_usage.go:41` | `readUsageChannels(ctx, ids, false)` |
| Channel detail | `GET /api/channel/:id/usage` | `controller/channel_usage.go:64` | `model.GetChannelUsageDetail` `model/channel_usage.go:71` | `readUsageChannels(..., true)` + `abilities` for enabled flags |

`readUsageChannels` (`model/usage_event_read.go:289-330`) selects
`channel_id, model_name, model_known, SUM(consume_count), SUM(gross_quota),
SUM(prompt_tokens), SUM(completion_tokens), MAX(last_used_at), SUM(pending)`
from `usage_hours` only. Enabled/configured model names come from the primary
`abilities` table (`channel_usage.go:82-90`), never from logs.

The two legacy log-aggregating branches named in the 2026-11-29 correction
(`GetChannelUsages` / `GetChannelUsageDetail` reading `Table("logs")`) **no
longer exist**. `last_used_at` is `MAX(last_used_at)` from the projection, so it
survives log deletion.

Frontend: `web/src/features/channels/api.ts:131,148`.

## 3. Model usage

| Surface | Endpoint | Controller | Reader | Source |
| --- | --- | --- | --- | --- |
| Rankings | `GET /api/rankings` | `controller/rankings.go`, `service/rankings.go` | `GetRankingQuotaTotals`/`GetRankingQuotaBuckets` `model/usedata_rankings.go:71,91` | `readUsageDashboard(..., []string{"model_name"})` |
| Model leaderboard | `GET /api/rankings/model-usage` | `controller/ranking_viewer.go:43` | `GetModelUsageTotals` `model/usedata_rankings.go:60` | `readUsageDashboard(..., model filter, nil)` |
| Per-model users | same endpoint | — | `GetModelUserUsageRanking` `usedata_rankings.go:27` | `readUsageDashboard(..., []string{"user_id"}, RankingLimit)` |

Frontend: `web/src/features/rankings/api.ts:30,49`.

`SumUsedToken` (the previously exported residual log aggregate at
`model/log.go:922` in the inventory) **has been removed** — no definition and no
caller in the tree. Its replacement `SumUsageEventTokens`
(`usage_event_read.go:181`) reads facts.

## 4. Dashboard and flow

| Surface | Endpoint | Controller | Reader |
| --- | --- | --- | --- |
| Model/hour chart | `GET /api/data/` | `controller/usedata.go:44` | `GetAllQuotaDates` `model/usedata.go:392` |
| Per-user chart | `GET /api/data/users` | `controller/usedata.go:65` | `GetQuotaDataGroupByUser` `model/usedata.go:370` |
| Self chart | `GET /api/data/self` | `controller/usedata.go:91` | `GetQuotaDataByUserId` `model/usedata.go:345` |
| Flow | `GET /api/data/flow` | — | `GetFlowQuotaData` `model/usedata_flow.go:28` |
| Flow self | `GET /api/data/flow/self` | — | `GetFlowQuotaData` (self scope) |

All four entry points follow the same two-phase shape
(`model/usedata.go:323-390`, `usedata_flow.go:29-44`): if lineage is **not**
installed, read the legacy `quota_data` aggregate and re-check installation;
if it became installed during that window, fall through to
`readUsageDashboard`. `readLegacyUsageDashboard`
(`usage_event_read.go:541-560+`) reads `DB.Model(&QuotaData{})` — the legacy
primary aggregate table, **not** `logs`.

`quota_data` is the accepted S7 baseline: an initially independent primary
aggregate, bounded by `LegacyQuotaDataMaxID` and byte-identical to the frozen
pre-cutover reader. It is not a serving fallback to diagnostic logs.

Frontend: `web/src/features/dashboard/api.ts:47,63,79`.

## 5. Usage-log summary cards

| Surface | Endpoint | Controller | Reader |
| --- | --- | --- | --- |
| Admin stat | `GET /api/log/stat` | `controller/log.go:308,319` | `model.SumUsedQuota` |
| Self stat | `GET /api/log/self/stat` | `controller/log.go:346,365` | `model.SumUsedQuota` |
| Rate curves | same endpoints (`include_rates`) | `controller/log.go:326,372` | `model.ReadUsageEventRates` |

`SumUsedQuota` (`model/log.go:913-918`) is now a one-line delegate:

```go
func SumUsedQuota(filter LogFilter) (Stat, error) {
	return SumUsageEventQuota(context.Background(), filter)
}
```

`SumUsageEventQuota` (`usage_event_read.go:153-179`) rebuilds the documented
semantics rather than `SUM(prompt+completion)`:

- `Quota` = `SUM(quota_magnitude)` over matching facts
- `Rpm` = `SUM(CASE WHEN occurred_at >= cutoff THEN 1 ELSE 0 END)`
- `Tpm` = checked add of the same 60-second window's raw prompt + completion
- `CacheReadTokens` = non-negative cache reads; `InputTokens` = prompt +
  Anthropic cache read + Anthropic cache write (semantic-gated, `:169-176`)
- any cache-metadata-unknown fact sets `CacheUsageUnknown`, and the caller emits
  both cache fields as `null` while keeping quota/rpm/tpm (`:164-168`)

`ReadUsageEventRates` (`:211-245`) buckets anchored at the requested start second
with modulo arithmetic, ≤1440 buckets, grouped before checked addition.
`GetLogsStat`/`GetLogsSelfStat` attach `coverage` from
`GetUsageStatisticsCoverage(facts, start, end)` (`controller/log.go:333,379`).

Frontend: `web/src/features/usage-logs/api.ts` (`GetLogStatsParams` /
`GetLogStatsResponse`, self-variant via `buildApiPath`), rendered by
`web/src/features/usage-logs/components/common-logs-stats.tsx` and the dashboard
`log-stat-cards.tsx`.

## 6. Log-table reads that remain (all intentional)

| # | Location | Purpose | Why it must stay log-backed |
| --- | --- | --- | --- |
| 1 | `model/log.go:746` (`GetAllLogs`) | admin list pagination count | describes retained rows; must shrink |
| 2 | `model/log.go:813` (`GetUserLogs`) | user list pagination count | same |
| 3 | `model/log.go:883` (`streamLogs`) | export / row iteration | actual retained records |
| 4 | `model/log.go:228` (`GetLogByTokenId`) | recent token rows | list view |
| 5 | `model/log.go:920-925` (`CountOldLog`) | cleanup progress | rows eligible for removal |
| 6 | `model/log.go:957-970` (`DeleteOldLogBatch`) | guarded deletion | source rows |
| 7 | `model/usage_event_retention.go:73` (`readUsageRetentionExtent`) | advisory verifier extent | observes the retained set |
| 8 | `model/usage_event_coverage.go:343` (`verifyUsageRetainedLogCoverage`, `Table("logs")`) | pre-activation proof | must confirm every retained row has a ready+applied fact |
| 9 | `model/usage_event_backfill.go:259` (`Table("logs")`) | bounded import | the only way to create facts from history |
| 10 | `model/log_request_detail.go:638` | request-content authorization | must bind to surviving rows |

Items 1–6 and 10 are the "retained-log" surface the PRD explicitly keeps.
Items 7–9 are operator/import-time, not serving.

Note on 8 and 9: these are the only two literal `Table("logs")` call sites in
non-test Go source. Neither is reachable from a statistics GET endpoint.

## 7. Gaps and limits

### 7.1 Coverage contract (the only substantive open item)

`readUsageDashboard` returns `ErrUsageStatisticsNotReady` on
`GetUsageStatisticsCoverage` failure (`usage_event_read.go:378-380`), on any
`invalid` row (`:515-517`), or when the bounded pending tail exceeds
`usageReadPendingLimit` (`:531-533`). `ReadUsageEventRates` does the same
(`:226-228`). This is the intended "unknown is not zero" contract, not a defect.

Consequence: with lineage not installed, the log-summary cards are served from
facts (`SumUsedQuota` never consults `UsageReadLineageInstalled` — by design per
the 2026-11-30 correction), while dashboard/flow/rankings read the legacy
`quota_data` baseline. The two can therefore disagree before activation. That
asymmetry is intentional and recorded in `implement.md`; it is a product
statement, not a reader gap.

### 7.2 `SumUsageEventTokens` is unexported-path only

`SumUsageEventTokens` (`usage_event_read.go:181`) exists and is correct, but
`SumUsedToken` was removed without a successor caller. If any out-of-tree or
future consumer needed `SumUsedToken`, it is a breaking removal. In-tree: no
caller — confirmed by full-tree search.

### 7.3 Semantic preservation verified, not executed

The cache/input semantics at `usage_event_read.go:134-135,169-176` and the
hour-projection cache markers (`:432-443`, `cache_unknown_count` /
`semantic_unknown_count` deliberately **not** netted against baseline ownership)
match `research/backend-statistics-inventory.md` §1 rules 1–6. I verified the
code shape only; no local execution per constraints.

### 7.4 Not covered by this audit

- ClickHouse log-store behavior (`LOG_DB` as ClickHouse) for items 7–9.
- Actual before/after log-deletion equality — that is the hosted acceptance
  criterion in `implement.md`, already recorded as passed on `b9818bb2c5`.
- Whether production lineage is installed. No production access; the code
  answers "what happens in each state", not "which state production is in".

## 8. Verification method

Read-only. Full-tree searches executed:

- `Table("logs")` across `model/*.go` → 2 hits (§6 items 8, 9)
- `Model(&Log{})` across non-test `model/*.go` → 6 hits (§6 items 1–6)
- `LOG_DB` across non-test `model/*.go` → confined to audit logs, request
  details, log storage, cleanup, backfill and coverage; no serving statistic
- `SUM(`/`COUNT(` across non-test `model/` → every usage aggregate lands in
  `usage_event_read.go` on `DB`, `usedata.go` on `quota_data`, or an unrelated
  domain (users, tokens, vendors, 2FA)
- controller layer → no direct `logs` table access; all statistics go through
  the `model` readers above
- service/router/middleware → no `model.Log` construction or `logs` query
- frontend → stats consumers are the endpoints in §2–§5

Static review only; no compiler, database, or frontend build was run.
