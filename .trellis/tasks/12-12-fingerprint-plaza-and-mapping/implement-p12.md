# Fingerprint Plaza backend — p12 implementation log

Worktree: `E:/MyNewProjects/Temp/new-api-fingerprint-plaza-20261212`
Base: `3de2bc138`. Contract source of truth: `15-12…/12-12-fingerprint-plaza-and-mapping/design.md` (frozen).
No local build/test/format was run. Verification is for root to schedule via the frozen v2.2 wrapper.

## Landed source files

| File | Purpose |
|---|---|
| `model/channel_model_fingerprint.go` | table model (added to `model/main.go` AutoMigrate), pair key, configuration digest, begin/complete fences, delete helpers |
| `model/channel_model_fingerprint_public.go` | public 5-field aggregation: group/model eligibility, priority tier, Weight+10, freshness, provenance revalidation |
| `model/channel_model_fingerprint_snapshot.go` | admin snapshot read with `fresh` + opaque `revision`, mapping revision fence, pair invalidation |
| `model/channel_key_entry.go` | `ChannelAllocationByPosition` revision + scope projection |
| `service/channel_fingerprint.go` | terminal callback wiring, `onAccepted` error path |
| `service/channel_fingerprint_job.go` | `cloneFingerprintAnalysis`, registry `remove` |
| `service/channel_fingerprint_preview.go` | `onAccepted` signature |
| `service/channel_fingerprint_scheduled.go` | CPU-guarded admission, single-flight per pair, terminal→snapshot projection |
| `controller/channel_fingerprint_snapshot.go` | public handler, admin snapshots, recheck |
| `controller/channel_fingerprint_mapping.go` | mapping preview/apply, cycle detection, atomic CAS + audit |
| `controller/channel_fingerprint_settings.go` | root settings GET/PUT |
| `setting/channel_fingerprint_setting.go` | validated scheduling DTO, default OFF |
| `router/api-router.go`, `router/channel-router.go` | endpoint registration |
| `model/option.go` | option write gate for the scheduling document |

## The three reported defects

1. **Allocation revision (P1)** — `model/channel_key_entry.go:893` restores
   `Revision: channel.KeyEntryRevisions[position]`. Regression:
   `TestChannelAllocationByPositionCarriesRevision`.
2. **Terminal mismatch verdict (P2)** — begin stores `IsRoutedMismatch: false`
   (no claim); completion computes `TopMatchedModel != stored.ModelName` and
   writes it. Regression:
   `TestChannelModelFingerprintRoutedMismatchFollowsDetection` (5 cases incl.
   alias A→B measured as A ⇒ false, and no mapping measured as B ⇒ true).
3. **Provider boundary in the fence (P2)** — digest payload now includes
   `channel.GetBaseURL()`. Regression:
   `TestChannelModelFingerprintCompletionFencesBaseURL`.

## Additional P2 from p13 (02:41)

Public reader now calls `PublicFingerprintSampleIsCurrent`, which requires the
measured `KeyEntryID`/`KeyRevision` to still exist and be public, the same
revision, the same mapping/scope/refusal state, and a recomputed configuration
digest equal to the stored one. A sibling public Key never inherits a sample.
Regression: `TestPublicModelFingerprintsRequireMeasuredAllocationProvenance`
(unchanged / key disabled / key retired / base URL edited).

## Focused selectors (for root to run through the frozen wrapper)

```
go test ./model/ -run 'TestChannelAllocationByPositionCarriesRevision|TestChannelModelFingerprintRoutedMismatchFollowsDetection|TestChannelModelFingerprintCompletionFencesBaseURL|TestPublicModelFingerprintsRequireMeasuredAllocationProvenance|TestPublicModelFingerprintsFreshnessGroupAndValueBoundaries|TestPublicModelFingerprintsUseHighestPriorityTierAndWeight'
go test ./setting/ -run 'TestChannelFingerprintSettings'
go test ./controller/ -run 'TestPublicModelFingerprintsResponseExposesOnlyFiveFields|TestPublicModelFingerprintsRejectsNonConcreteAndForeignGroups|TestChannelFingerprintSnapshotsReadAndFreshness|TestChannelFingerprintMappingPreviewApplyCAS|TestChannelFingerprintMappingRejectsCycleAndUnconfirmedOverwrite|TestChannelFingerprintSettingsRoundTrip'
```

Three-database matrix: run each model selector with
`TEST_TASK_DB_DIALECT=sqlite|mysql|postgres` plus `TEST_MYSQL_DSN` /
`TEST_POSTGRES_DSN`; the controller selectors use `TEST_CHANNEL_SQL_DSN` for
MySQL/PostgreSQL. Fresh + released-upgrade + double startup remain root gates.

## Not yet done

- Option map initialization/default seeding for `channel_fingerprints` on
  startup (GET currently falls back to defaults when absent).
- Scheduler tick that walks the whitelist on the existing leased system task.
- Conflict/permission HTTP tests, and migration idempotency evidence.
