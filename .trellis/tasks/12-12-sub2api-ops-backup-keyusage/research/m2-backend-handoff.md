# M2 bounded backend slice — implementation boundary

Status: IN PROGRESS, source only. Worktree `E:/MyNewProjects/Temp/new-api-sub2api-ops-backup-keyusage-20261212`; requested baseline `9c7ed1f639505ab111a633c30d4dc3ef55793a1b` is an ancestor of observed HEAD `2c9c26a6105d995989d5175bee419c08eee8ff4f` (the parent's M3 tests-only commit).

## Smallest gap and owned paths

The child design already requires portable untrusted archives and a crash-sticky global restore fence, but no M2 implementation exists. This slice owns only new `service/backup_archive.go` (typed canonical bounded archive codec), `service/backup_store.go` (encrypted private manifest-owned files), `service/backup_restore_gate.go` (inspection and externally verified prerequisites), `model/system_operation_lock.go` (durable singleton/CAS), `model/backup_archive.go` (durable inventory/retention fences), one consolidated `service/backup_m2_test.go`, and this handoff. No parent M3 WIP/test, existing source, defaults/options, frontend or workflows are edited.

Archive bytes -> bounded gzip/USTAR decoder -> canonical manifest and typed JSONL validation against an explicit trusted schema -> immutable digest -> owner/archive-bound encryption -> durable inventory. Restore authorization -> current singleton owner/generation/phase -> digest-bound expiring inspection -> external all-node maintenance/drain verifier -> independently verified pre-restore safety snapshot -> CAS to crash-sticky restoring. No HTTP destructive route, complete row exporter/restorer, local fake maintenance authority or success stub is introduced. Missing integration/verifier/schema/migration is a closed gate, not success.

## Validation boundary

Per dispatch no local build/test/format/lint/database, wrapper, commit or push. Tests are authored, not executed. The parent/coordinator schedules permitted verification and actual SQLite/MySQL/PostgreSQL fresh + released-upgrade + startup twice, independent log topology and multi-node/crash verification. Startup migration and all-node admission/background-writer fence are not wired by this slice because existing files are outside ownership. ClickHouse destructive restore is rejected.

OWASP Authentication, Session Management and CSRF Prevention Cheat Sheets were fetched from the OWASP public source and read in full before implementation (2026-12-13). Applicable controls: server authorization and fresh target-bound reauthentication, expiring/non-replayable sensitive-action proof, audit before disclosure/destruction, no secrets/proofs/session IDs in logs, bounded untrusted input and encrypted backups; no compliance claim. The production authority for these controls remains an injected required interface with no permissive implementation.
