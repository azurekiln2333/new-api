# Repair Key model controls and mapping popups

## Goal

Restore Key-scoped testing, mapping popup visibility, model shortcuts and compact model lists

## Requirements

- Selecting another stable Key or Auto resets the explicit All channel models diagnostic override. Normal candidates follow effective Key scope, including mapped upstream targets.
- Translate actual scope selector keys through the seven-language hosted generator.
- Model-mapping suggestion popups remain visible inside modal/viewport boundaries, with keyboard selection and scrolling preserved.
- Add a direct Model mapping entry in the Key model editor, preserving the current stable allocation/revision and unsaved model draft.
- Expose one action to remove mapped upstream IDs while preserving request aliases and unrelated names. Reuse existing target-removal logic; explicit removal from all-model scope materializes the current catalog minus targets into an allowlist before saving.
- Available models in the Key table use a bounded summary; clicking opens a scrollable full-list dialog with copy behavior. Start columns with allocation ID, Key name once supported, masked Key, status, upstream protocol and models; remark is independent.
- Diagnostics can select Keys beyond the first 100-row server page while preserving pagination, cancellation and identity checks.

## Acceptance Criteria

- [ ] Hosted regressions cover Key switches after all-mode, empty/all/legacy scopes, mapped aliases, page 2, stale requests, nested popup selection, editor draft preservation and target removal.
- [ ] Existing authorization, stable identity, billing and routing eligibility remain enforced.
- [ ] CI frontend checks and controller tests pass on the captured SHA. No local build/test/format/lint/typecheck/probe/install/generation/DB operations.

## Notes

- User requested immediate execution; all work stays in E:/MyNewProjects/My2KProjects/new-api. Preserve peer changes. No new worktree, backup or deletion.
