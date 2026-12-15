# Fingerprint Plaza backend — three-database verification plan

Worktree: `E:/MyNewProjects/Temp/new-api-fingerprint-plaza-20261212`
Contract: `12-12-fingerprint-plaza-and-mapping/design.md` (frozen).
Local execution is not performed by p12. Root schedules through the frozen v2.2 wrapper.

## Table introduced

`channel_model_fingerprints` (`model.ChannelModelFingerprint`), primary key
`pair_key char(64)`, indexes `ix_channel_fingerprint_channel_model (channel_id)`
and `ix_channel_fingerprint_fresh (sampled_at, status)`. Registered in
`model/main.go` AutoMigrate, so it follows the existing startup migration path
and never touches the separate LOG_DB.

## Matrix to run

For each dialect — SQLite (fresh temp file), MySQL >= 5.7.8, PostgreSQL >= 9.6:

1. **Fresh database**: start the binary with an empty DSN twice.
   - First start: table, indexes, no rows, no error.
   - Second start: AutoMigrate is idempotent — no `ALTER TABLE`, no error.
2. **Released upgrade**: start the latest released image against a database
   created by that release, then start this build on the same database twice.
   - Existing `channels`, `abilities`, `channel_key_entries` rows unchanged.
   - Existing unique indexes and constraints preserved.
   - `channel_model_fingerprints` created once; row count stays 0.
3. **Feature behaviour**: run the focused selectors below with the dialect's DSN.

## Selectors

Model layer (uses `TEST_TASK_DB_DIALECT` + `TEST_MYSQL_DSN` / `TEST_POSTGRES_DSN`):

```
go test ./model/ -run 'TestChannelAllocationByPositionCarriesRevision|TestChannelModelFingerprintRoutedMismatchFollowsDetection|TestChannelModelFingerprintCompletionFencesBaseURL|TestPublicModelFingerprintsRequireMeasuredAllocationProvenance|TestPublicModelFingerprintsFreshnessGroupAndValueBoundaries|TestPublicModelFingerprintsUseHighestPriorityTierAndWeight'
```

Setting layer (pure validation, no database):

```
go test ./setting/ -run 'TestChannelFingerprintSettings'
```

Controller layer (uses `TEST_CHANNEL_SQL_DSN` for MySQL/PostgreSQL):

```
go test ./controller/ -run 'TestPublicModelFingerprintsResponseExposesOnlyFiveFields|TestPublicModelFingerprintsRejectsNonConcreteAndForeignGroups|TestChannelFingerprintSnapshotsReadAndFreshness|TestChannelFingerprintMappingPreviewApplyCAS|TestChannelFingerprintMappingRejectsCycleAndUnconfirmedOverwrite|TestChannelFingerprintSettingsRoundTrip|TestChannelFingerprintSchedulerGating'
```

## Release gates still open

- Real MySQL and PostgreSQL runs of the model and controller selectors.
- Released-image upgrade run with recorded server versions.
- Double-start idempotency evidence captured from the startup log.
