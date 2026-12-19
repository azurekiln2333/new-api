# R71/R69 clean integration from released main

## Goal

Compare `origin/feat/r71-secret-rotation-20261214` and `origin/fix/r69-request-reservation-20261214` to released `origin/main` (`8c72298c483f2b5d379a11023d5363f5a250f11f`). Bring only independently confirmed missing R71 and R69 behavior plus its regression tests into the clean task worktree `E:/MyNewProjects/Temp/new-api-feat-r71-r69-clean-20261217` on `feat/r71-secret-rotation-r69-reservation-20261217`.

## Requirements and constraints

- Never modify the main checkout.
- Preserve protected project identity and all P0 hot-path, queue, admin exemption, snapshot-symmetry and PostgreSQL DSN requirements.
- Do not change `web/scripts/add-missing-keys.mjs`; do not commit or push.
- Do not run local `verify.ps1`, `go test`, Vitest, Rsbuild, frontend build or full build. Perform source review, `git status` and `git diff --check` only; hand off for Codex review and shared GitHub Actions.
- Do not use unbounded `rg`, `find`, `fd.exe`, or recursive `Get-ChildItem`. Use `git ls-files` and `git grep` scoped to needed subdirectories/files.
- Preserve all behavior present on `origin/main`; do not transplant unrelated post-main removals or feature reversions from either remote branch.

## Acceptance criteria

- R71: versioned secret envelopes retain v1 reads and session-secret fallback, previous read keys are explicit and bounded, new writes use the current key, supported rows can be rewrapped, and fingerprints reveal no key material. Active node heartbeats report the current fingerprint. A Root-only API identifies live mismatched/unreported nodes and the existing instance panel visibly surfaces both categories with translated copy in all seven locales. Tests cover key rotation/legacy envelopes and node status classification/API behavior.
- R69: Realtime socket activity reserves the cumulative session requirement before returning successful `response.done` events, commits each response's usage once, and final settlement/refund runs once. Inline media payload bytes do not inflate text holds or select text-length tiers, while request text remains conservatively reserved and media keeps its existing separate estimate. Regression tests cover repeated realtime responses/failure/disconnect and multi-protocol inline media/text boundaries.
- `git diff --check` and clean-scope review pass. No local build or test success is claimed; the handoff names hosted checks required.
- Write `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/handoff-20261217-r71-r69.md` with final line `STATUS: DONE` after source and diff checks.
