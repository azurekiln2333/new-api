# Fingerprint Plaza backend — p12 frozen handoff

Worktree: `E:/MyNewProjects/Temp/new-api-fingerprint-plaza-20261212`
Base HEAD: `3de2bc138d0283564492e38421e1feaae89b13ad`
Owner: p12 (backend only). p13 read-only review, pZ UI, pY Git/CI.

No formatter, build, test, install, wrapper or Git command was run to produce
this file. Every SHA-256 below is the raw digest of the file as saved.

## 1. Formatting

Gofmt alignment belongs to the root toolchain/CI. p12 does not run or emulate a
formatter. The files listed here are the ones the owner wrote; if `gofmt -l`
reports them, that is a root-side format pass, not a source change.

Known alignment-only deltas in p12-authored files (no semantic effect):

- `controller/channel_fingerprint_mapping.go` struct blocks (lines 18-26, 30-33).
- `setting/channel_fingerprint_setting.go` `ChannelFingerprintSettings` block.
- `model/channel_model_fingerprint.go` status/error constant blocks and the
  `ChannelModelFingerprint` struct.
- `model/channel_model_fingerprint_test.go:52-56` fixture struct.
- `controller/channel_fingerprint_plaza_test.go:158-159,210-216,251`.
- `middleware/access_token_routes.go:45-58` (one pre-existing column drift).

## 2. F1 — public aggregation no longer scales with channel/model pairs

Fixed in this session, in the existing suite (no new test file).

`model/channel_model_fingerprint_public.go` now:

1. resolves every candidate model's explicit priority in one batched read
   (`loadModelChannelPriorityScopes`), not one read per (channel, model);
2. computes each model's highest effective tier in memory;
3. loads every top-tier pair with one bounded `pair_key IN (...)` set instead of
   one query per returned model;
4. keeps the five-field DTO, the public provenance revalidation
   (`PublicFingerprintSampleIsCurrent`), freshness/zero/nil rules, and the
   Weight+10 tier mean unchanged.

`model/model_channel_priority.go` gained the batch loader and its
`modelChannelPriorityScopes.effective` resolver; the single-model loader is
unchanged and still used by routing/mutation paths. `modelChannelPriorityScopeBatch`
and `publicFingerprintPairBatch` cap each statement at 200 keys so a large group
stays inside SQLite/MySQL/PostgreSQL statement limits; statement count is
constant for a given input size, never per pair.

Regression (existing file, `model/channel_model_fingerprint_test.go`):
`TestPublicModelFingerprintsResolvePrioritiesInOneRead` builds 2 channels x 6
models with one exact-group override, counts `ModelChannelPriority` query
callbacks, asserts the override still decides the tier, and asserts the priority
read count stays <= 2 (a per-pair lookup would be 12).

## 3. Production source (backend tree only)

| SHA-256 | bytes | path |
|---|---|---|
| `6CAE78A80497B855C00F0F9040FA683370F0A22E4970464E11D471B947C302C3` | 99489 | model/channel.go |
| `13893D53484888C4014A58B7BA49BDC1F83B15B5B6DC3A979D57EFC0F2DB7FAF` | 42524 | model/channel_key_entry.go |
| `9D42502D4865AB88528B7839F73C9D18F5A74A349D699BC46C316237BB9FF268` | 14798 | model/channel_model_fingerprint.go |
| `8F118F4C9D4B5ADD1AE4697744C99233437047C46E8A28AE9095C1DE87C64608` | 12336 | model/channel_model_fingerprint_public.go |
| `A3C36210B315DCB61DE7C0F2DF77A2F60437C20631525C505136A2F1DE37CA14` | 6856 | model/channel_model_fingerprint_snapshot.go |
| `A960D12C5FF9AF27F3BC3ED206737E4CDF71A39551EE281554E56FBA778DC676` | 26305 | model/channel_publication.go |
| `FF888D9635931B680FABF0F975BCE611E403EBE55D9AD501914539B30F606EF9` | 35877 | model/model_channel_priority.go |
| `305BD247F8E270D4CFABAB224200B7BB0C34080977E4270B0DB5B3382496F10F` | 17618 | model/model_meta.go |
| `0321C593A030091C160C35D3194DEF63DA1150052A1D87FA46E5760A603AFE47` | 27857 | model/main.go |
| `00FC7340EF835ED88E3E4B61107D8E8269106493A0BD5B93B96E790E27EBA07B` | 46448 | model/option.go |
| `7D7F52630D3A95A1D09EC2EC0332C294D9811A0675A2BDD6846EA758F3B97F21` | 21501 | model/system_task.go |
| `F685FEE9C834A8BB64E8A1FC4E135B57D11AAC5B4B6C18810989585DE5DB35EA` | 74601 | controller/channel-test.go |
| `A96E3AE7CFDB7BE43D2C7B80A241D6928CDBD5148BE2196DFBDBE18071A8C1AD` | 32518 | controller/channel_fingerprint.go |
| `6439C1C195B95C4AD6164011260ACCBD40EDA7977335F5412D3FE47F418599C6` | 14209 | controller/channel_fingerprint_mapping.go |
| `EBAE85CAC04CD2648AC1A59B2FB7A16369186A794C01D9ACED2F19C37D17EB76` | 6281 | controller/channel_fingerprint_scheduler.go |
| `F7A615EE8C0B5986F23F60C24D74BC2CF71F180CCCB264DD4736268EE0748453` | 1961 | controller/channel_fingerprint_settings.go |
| `91DFFA6FCECE0D2C017D95C3A44F0A42716C9409C8D26ABD5F12D564C5AA6A00` | 4562 | controller/channel_fingerprint_snapshot.go |
| `119D327C691D5944928E02B4F4EEE77CCB6A15A48AB240DFE3B617C8369CED75` | 10149 | controller/system_task_handlers.go |
| `ACCAF48E96F1FB9CD00EF5D627EEEB8E27A1C926FC3AA896B75038E5D21BFB8B` | 27307 | middleware/access_token_routes.go |
| `44C1845BCD4A31EBD760751D7AEAAF2515CF81BBA6F45B396D754FCA8A176437` | 33502 | router/api-router.go |
| `57412824CD7D362634456746960029CF0AEAC94F7572B9D063AD213B5892922F` | 12855 | router/channel-router.go |
| `E5A9A793BB9C047813DA77F706A16D031EE761FB812ACDD9D01A28D44E095CB3` | 21900 | service/channel_fingerprint.go |
| `8E074CA4EAA06D30225D82122EF211BFD9B1EED5A1760B39DD6039ECC9807B1D` | 9817 | service/channel_fingerprint_job.go |
| `8E2BD5A6EB1D31D847A3A49307677CF321331BAE98DE8538EC9A2128AE6325C7` | 19657 | service/channel_fingerprint_preview.go |
| `0F6CDFFC5951012AA067DF357638019EC337FC240C59169B6B4BA41007F231AE` | 10245 | service/channel_fingerprint_scheduled.go |
| `8215865FBF0A7A8D756ECDC9035C8278724A3136BD15C99FCEB779AC14FC7E5D` | 784 | service/channel_fingerprint_settings.go |
| `AF257DB08294F283CA2CFA2D907435D1F804B22382C1F779B6B9D6103EB5DA36` | 4818 | setting/channel_fingerprint_setting.go |

`.github/workflows/ci.yml` `8EE371609741742EE2C7092D6BE55C775C9F69D7EC88751F66B95CB950A797E6`
and `.github/scripts/released_migration_probe.go`
`670DEBF639A117BC3DEE7B1E1F6D2A880936F722512E8157810F5199C21A2B16` are unchanged
and owned by root: the ci fingerprint step still runs `-run 'TestFingerprint'`,
which does not match `TestChannelFingerprint*` / `TestPublicModelFingerprints*`,
and the probe has no `channel_model_fingerprints` assertions.

## 4. Tests (separated from production)

| SHA-256 | bytes | path |
|---|---|---|
| `9885E4131825F187A869FBF7C8233A0018217FF3A73E33F8B7B6B85B994A5FB3` | 22593 | model/channel_model_fingerprint_test.go |
| `D82833103F40114CFE60C9636E165C1628C54D4D7774CBDFAC22AFBB99112DC6` | 32005 | controller/channel_fingerprint_plaza_test.go |
| `C653E5E05E85D130412A57888A9B28B9E632413B984B05FC6ED62ED0D9B0E47F` | 56188 | service/channel_fingerprint_test.go |
| `4AC61505E8BC6A47B52B2320B07A9E5675A5A6C7C6F4E49F7A9CD33C806E0DCD` | 14213 | router/channel_router_test.go |
| `0450238DF9967EA8219FD9CB76BDDCE3CF370631F957960F2401778DEDBD72E5` | 88064 | controller/channel_create_test.go |
| `6BFD62DF0A7AA0E715EB96B4EAE7946DC557227E63287E61F3E8B1FB45D0D9DE` | 23696 | model/channel_plugin_credential_test.go |

Concentrated selectors (one command per package; all names exist in the files
above):

```text
go test -p 1 -count=1 -v ./model -run '^(TestChannelAllocationByPositionCarriesRevision|TestChannelModelFingerprintRoutedMismatchFollowsDetection|TestChannelModelFingerprintCompletionFencesBaseURL|TestChannelModelFingerprintPrunedWhenModelRemoved|TestChannelModelFingerprintPrunedByTagBulkEdit|TestPublicModelFingerprintsRequireMeasuredAllocationProvenance|TestPublicModelFingerprintsFreshnessGroupAndValueBoundaries|TestPublicModelFingerprintsResolvePrioritiesInOneRead|TestPublicModelFingerprintsUseHighestPriorityTierAndWeight)$'

go test -p 1 -count=1 -v ./controller -run '^(TestPublicModelFingerprintsResponseExposesOnlyFiveFields|TestPublicModelFingerprintsRejectsNonConcreteAndForeignGroups|TestChannelFingerprintSnapshotsReadAndFreshness|TestChannelFingerprintMappingPreviewApplyCAS|TestChannelFingerprintMappingFollowsRelayBaseNameHops|TestChannelFingerprintMappingRejectsUnconfirmedOverwrite|TestChannelFingerprintMappingRejectsStaleProvenance|TestChannelFingerprintProbeSelectionModes|TestChannelFingerprintSettingsRoundTrip|TestChannelFingerprintMappingAllowsSelfMapAndRejectsEffectiveKeyCycle|TestChannelFingerprintMappingRejectsSupersededSnapshotRevision|TestChannelFingerprintSchedulerGating)$'

go test -p 1 -count=1 -v ./service -run '^(TestChannelFingerprintRunHonorsCallerCancellation|TestChannelFingerprintProbeAdmissionRunsBeforeEveryProbe)$'

go test -p 1 -count=1 -v ./router -run '^TestChannelFingerprintRoutePermissions$'

TEST_TASK_DB_DIALECT=mysql|postgres go test -p 1 -count=1 -v ./model -run '^(TestChannelModelFingerprintPrunedByTagBulkEdit|TestPublicModelFingerprintsResolvePrioritiesInOneRead|TestPublicModelFingerprintsUseHighestPriorityTierAndWeight|TestPublicModelFingerprintsRequireMeasuredAllocationProvenance|TestPublicModelFingerprintsFreshnessGroupAndValueBoundaries|TestChannelModelFingerprintPrunedWhenModelRemoved|TestChannelModelFingerprintCompletionFencesBaseURL|TestChannelModelFingerprintRoutedMismatchFollowsDetection|TestChannelAllocationByPositionCarriesRevision)$'
```

The three-database run above is the model-level matrix the existing
`useScheduledChannelDatabase` helper already supports via `TEST_TASK_DB_DIALECT`.
Root owns wiring these selectors into `.github/workflows/ci.yml` and the released
migration probe; p12 does not edit CI.

## 5. Migration surface (root verification gates)

`model/main.go` AutoMigrate includes `&ChannelModelFingerprint{}` for the main DB
only; `model/channel_model_fingerprints` is a `char(64)` digest primary key
(`pair_key`), portable `text`/`decimal`/`bigint` columns, and a
`(channel_id, model_name)` plus `(sampled_at, status)` index. No dialect-specific
SQL. The LOG DB is untouched. Fresh create, latest-release upgrade and a second
startup on real SQLite/MySQL/PostgreSQL remain root-run gates; p12 did not run
them.

## 5b. Task documents

| SHA-256 | bytes | path |
|---|---|---|
| `7B8C4905EF63EDBEF552F9942548901BA6CA9C64F3DD1FDEA8E65A529592A9D5` | 8848 | .trellis/tasks/12-12-fingerprint-plaza-and-mapping/design.md |
| `BEBCD3E79E17C08C306F7CA50561679E8DBEA8475B6C2D26B22B542B848B9E13` | 4491 | .trellis/tasks/12-12-fingerprint-plaza-and-mapping/implement-p12.md |
| `A36EBC6440EEFB8A15C9645D5692CBD2C3614942F4CACE3BDBB9B9D4CF8FECAF` | 9724 | .trellis/tasks/12-12-fingerprint-plaza-and-mapping/pz-realtime-fixture-p12.md |
| `5F237A8F66AAB94AD75950B3BC4CF711F73B0AD23CCF6B194183910426D87942` | 2668 | .trellis/tasks/12-12-fingerprint-plaza-and-mapping/verify-matrix-p12.md |
| `2D20B68CB6488F214CF5F100FCA689F95513CC764AE9CF1B4B0C72893056853E` | 10257 | .trellis/tasks/12-12-fingerprint-plaza-and-mapping/freeze-p12.md (this file, pre-edit of this row) |

## 6. Open items not owned by p12

- CI selectors and released-migration probe assertions for the snapshot table.
- The three-database fresh/upgrade/twice-startup execution record.
- A gofmt pass over the alignment deltas in section 1.
- p13's independent re-read of the frozen hashes above.
