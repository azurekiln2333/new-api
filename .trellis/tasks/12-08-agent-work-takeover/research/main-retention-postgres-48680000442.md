# Research: main release PostgreSQL capacity-reclamation failure

- Query: Identify the precise failed assertion in main release run 48680000442 and the smallest owning source boundary
- Scope: mixed (downloaded hosted evidence, exact main source, PostgreSQL documentation)
- Date: 2026-12-11

## Findings

### Exact failure

The only failed step in database job 149659026149 is step 39, `Verify log retention across relational and ClickHouse log stores`. The tested source is main commit `82bf991dad7cf644e4d4e287b63d989edb8e0d08`. Current GitHub main was independently checked through the commits API and still equals that SHA.

The complete job log is `E:/MyNewProjects/Temp/new-api-main-ci-48680000442-20261211/job-log.txt`. Its relevant lines are:

- 72434: enters `TestLogRequestDetailCapacityReclamationDatabaseMatrix/postgres/shared/released_upgrade`.
- 72435: isolated database `newapi_request_log_fd780968173d4e4ea2e8db8b6f0a49c1`.
- 72436: PostgreSQL 16.16 (Debian 16.16-1.pgdg13+1).
- 72437-72442: `model/log_format_test.go:668` fails `assert.Less(after, before)` with `5988352 is not less than 5947392`; assertion message is `VACUUM must at least truncate this completely empty payload/TOAST fixture`.
- 72443: production result is `maintenance=reusable`, `bytes_before=5947392`, `bytes_after=5988352`. Growth is 40,960 bytes.
- 72433: the preceding PostgreSQL shared/fresh variant passed, before=5947392, after=163840.
- 72448: PostgreSQL independent/fresh passed, before=5947392, after=163840.
- 72449 onward: PostgreSQL independent/released_upgrade passed too. SQLite, MySQL and ClickHouse reclamation variants passed.
- 72711: step exits 1 after this one assertion. Retention, logical capacity and deletion-publication suites pass in that same step.

The earlier artifact `database-integration-tests.log` is the broad initial contract execution at approximately 01:21 UTC, rather than step 39's later 01:53 UTC execution. Its four selected suites all pass. It therefore cannot disprove the later failure or substitute for the job log.

### Smallest source boundary

- `model/log_format_test.go:564-734`: existing real database reclamation matrix. `:565` ignores the upgrade boolean; fresh/released_upgrade labels execute the same setup and migration twice. There is no distinct legacy schema seed in this particular test.
- `model/log_format_test.go:575-585`: deterministic approximately 5.38 MiB payload creates actual TOAST/file allocation.
- `model/log_format_test.go:609-615` and `:659-664`: reads before/after through `GetLogStorageTables`.
- `model/log_format_test.go:617`: deletes the payload successfully.
- `model/log_format_test.go:626-627`: calls the real maintenance function and requires no error; this passes.
- `model/log_format_test.go:666-668`: correctly asserts `reusable`, then additionally asserts physical shrink. This second assertion is the exact failing owner.
- `model/log_request_capacity.go:271-272`: explicitly states ordinary PostgreSQL VACUUM makes space reusable, not necessarily smaller.
- `model/log_request_capacity.go:347-351`: executes `VACUUM (ANALYZE) "log_request_details"`; errors become failed; successful completion returns reusable. No maintenance error occurred in the failing hosted run.
- `model/log_storage.go:42-43`: bytes are `pg_total_relation_size(to_regclass(?))`, so the observed value includes PostgreSQL relation/index/TOAST allocation rather than logical payload bytes.
- `model/log_format_test.go:1255-1301`: each external fixture creates an isolated database, restricts connections to one and closes/drops in cleanup.

Exact source verification used the GitHub contents API at the tested SHA; decoded file bytes equal current local source hashes:

| Path | SHA256 |
| --- | --- |
| model/log_format_test.go | FB1BAF300593A3643E1589D81CAAFC6BD21A2E8109596951F532032B2AA042F2 |
| model/log_request_capacity.go | 60BDBAE73100B1219929834BE7FA9C01FE26573E5681F75CE5B683C88634EC05 |
| model/log_storage.go | 0EB03208AD7DA5EC5304F25B161B8C997FF1B359FE4BB259C5A2265E467D0D2D |

### Contract and disposition

The exact failure is an overstrong physical-shrink test oracle. It does not demonstrate a product-maintenance failure: deletion, VACUUM execution and reusable state all succeeded. Ordinary VACUUM is allowed to retain relation allocation. A completely empty payload fixture does not make OS truncation an unconditional PostgreSQL promise.

The smallest owning correction belongs in the PostgreSQL branch of the existing `model/log_format_test.go` matrix, rather than changing production to VACUUM FULL, TRUNCATE, retries, or a table rewrite. Preserve the real database matrix, deletion/data correctness, successful maintenance and truthful reusable state. Replace the unconditional physical-shrink promise with PostgreSQL-appropriate actual maintenance/reuse evidence; do not merely weaken it to an arbitrary tolerated size or remove the physical behavior coverage without replacement. The implementing owner must select and validate that evidence on the supported PostgreSQL versions.

The precise server-internal reason truncation did not occur in this one run is not recorded. The evidence does not distinguish an opportunistic lock/snapshot/autovacuum interaction. The 40,960-byte size increase alone is not proof of any particular cause. A focused hosted rerun with server vacuum diagnostics can resolve that mechanism if required.

## External references

Official PostgreSQL 16 pages were read through direct HTTPS requests (web tool returned empty results in this session):

- https://www.postgresql.org/docs/16/sql-vacuum.html — ordinary VACUUM reclaims storage for reuse and generally does not return it to the OS; TRUNCATE attempts to remove empty tail pages and requires ACCESS EXCLUSIVE lock.
- https://www.postgresql.org/docs/16/routine-vacuuming.html — standard VACUUM returns tail pages only in the special case where they are entirely free and an exclusive lock is easily obtained. VACUUM FULL is a separate rewrite.

## Related specs

- `.trellis/spec/backend/logging-guidelines.md:77-78`: PostgreSQL deletion makes space reusable; VACUUM FULL / pg_repack is a separately authorized operational action, never automatic application cleanup.
- `.trellis/spec/backend/logging-guidelines.md:135-176`: actual storage/retention matrix, exact final source and no compatibility claims from source-only inspection.
- `.trellis/spec/backend/database-guidelines.md`: real three-database verification and explicit fixture initialization.
- `.agents/rules/billing.md`: read in full because the existing selected capacity matrix includes task/pending-settlement protections; no billing behavior was changed or proposed.

## Caveats / Not Found

- Read-only research; no product files, Git state, task state, or runtime configuration changed. No local product test/build/format/install command ran.
- Role-required research file is the only write.
- No assertion of new CI success or release success. Root owns implementation assignment, hosted validation and release.
