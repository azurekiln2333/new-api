# Notice M2e backend boundary

The existing Notice string API and numeric announcement interactions remain independent. New Notice endpoints expose aggregate and viewer state for SHA-256 of the current SQL Notice after ECMAScript trim semantics. Writes lock the authoritative Notice row and atomically upsert one `(notice_hash,user_id)` interaction, then read its response before commit. Read time and desired like state are independent. Empty current content is unavailable; a stale revision is HTTP 409 with `NOTICE_REVISION_MISMATCH`.

Owned implementation: new model/notice_interaction.go and controller/notice.go; narrow router registration, PAT-policy declarations, model startup migration, and released migration probe. One new controller/notice_test.go uses baseline types and real router registration so tests-only fails on missing HTTP routes. No frontend/settings or shared authentication implementation changes. The CI owner receives exact three-engine/race commands; this worker runs no product validation.

Validation must include actual SQLite/MySQL/PostgreSQL HTTP regressions, concurrent idempotence, storage rollback and generic errors, fresh/released upgrade/two-startup migration preservation and the existing browser matrix. Static source delivery is not a passing verification result.
