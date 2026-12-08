# Takeover coordination design

## Authority and boundaries

This is the parent coordination task for inherited deliverables. Its direct work is handoff recovery, ownership reconciliation, Git/CI integration and durable delivery evidence. It introduces no application API or schema. Existing feature worktrees remain the implementation boundary; independently delivered new slices can receive child tasks when scheduled, with explicit prerequisites and feature-specific planning artifacts.

Current user instructions and the active Trellis workflow take precedence over historical session notes. In particular, the old session's refusal to create Trellis tasks was superseded by the user's explicit 2026-12-08 approval. Closed supervisors receive no continuation messages. Existing Pi assignments are preserved; this task does not reset their sessions or change their models merely to acknowledge the handoff.

## Ownership and dependency flow

`research/handoff.md` is the ownership and evidence index. The original queue files remain the detailed source requirements. The next implementation dispatch includes the exact active task, worktree, owned files, acceptance tests and the instruction to preserve other agents' edits.

The shared `e2e/web/` authentication/API helpers are a prerequisite for browser cases in multiple feature branches. The helper owner publishes actual exports before consumers integrate; feature owners must not invent incompatible helper interfaces or duplicate setup/login stacks. Browser tests use the real application and admin APIs under the existing isolated test contract.

The root coordinator owns commits, pushes, PR integration, final-head CI checks and release tracking. Reviewers report actionable bugs with paths and line numbers. Existing source DONE reports mean only the named source work is ready for verification.

## Integration contracts

### Key model draft additions

The requested two buttons belong in the existing `MultiKeyModelsEditor` toolbar in the #63 worktree. Its parent already supplies channel models and channel/Key/effective mappings, so no API expansion is needed. Reuse the shared mapping-source/missing-model helpers and current Button/MultiSelect composition. Resolve mapping from the existing effective mapping logic, append source IDs only, retain draft entries, and deduplicate exact model IDs. An explicit action on an all-model draft materializes its current channel models into an allowlist before appending; opening/canceling retains existing behavior. Disable actions while saving/discovering and when there is nothing applicable to add.

Implementation owns only the Key editor, its existing regression suite, scoped E2E case and any required translation generator entries. Do not change shared components or the channel editor's behavior. The new native implementer must publish tests before production is committed; root owns hosted red/green evidence and integration with #64.


- Before consuming a worktree: read status, current HEAD, the owner's handoff and actual diff. Stage only the accepted files.
- Preserve the tests-first sequence already begun on #63. Confirm the failed test identities from run `47974691465` before committing its three pending implementation files; a generic failed job is not sufficient red evidence.
- Main already contains changes not present in older feature bases. Resolve each conflict from both intents and retain existing regression coverage; never project an entire old file over main.
- Frontend changes retain the project's component reuse, i18n and browser acceptance requirements. Billing, authentication and database work load their specific mandatory guidance before implementation/review.
- Database changes require real SQLite, MySQL and PostgreSQL evidence, plus fresh/released-schema repeated-startup checks when the schema changes. Source inspection is not database validation.
- Hosted CI remains the execution venue inherited from the work queue. The takeover performs no local product test/build/format/install command.
- A passing PR does not establish a successful release or deployed version. Record all three observations separately.

## Known integration risks

The old notes report GitHub artifact-download TLS failures; diagnose the actual download when needed and use available CI evidence without changing system proxy configuration. Pi panes show upstream connection failures; distinguish a stopped request from completed work before recovery. The old watcher can repeatedly send continuation prompts, so establish one named owner before starting any replacement monitor.

The raw-log work has two separate blockers: absent browser helpers and an old locale-authoring instruction conflict. Resolve it against the current i18n skill and session authorization when that slice is scheduled; do not silently omit translations or widen into unrelated locale changes.

## Rollback and preservation

Do not reset shared worktrees, delete uncommitted files or force-push inherited branches. Preserve obsolete unique branch commits with archive tags before branch cleanup. Move verified retired worktrees with `git worktree move` into the recycle directory, checking resolved source/destination paths first. Revert an accepted feature through a reviewed Git change when needed; do not perform production data rollback as part of this task.
