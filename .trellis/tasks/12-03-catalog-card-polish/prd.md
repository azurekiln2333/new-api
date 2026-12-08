# Polish channel and model catalog cards

## Goal

Fill card rows, show five stable status segments and add success-rate sorting

## Requirements

- Channel and model cards fill incomplete last rows adaptively, retaining responsive full rows of up to three cards and stable drag identities. No dummy cards.
- Model cards always show five equal-width status segments. Up to five latest valid observations fill slots; missing slots remain gray. One observation means one colored slot and four gray, never one stretched bar.
- Keep the card compact; detailed performance remains available through the existing detail action, including keyboard access.
- Add success-rate sorting across the entire filtered model list before pagination, using the displayed summary window. Unknown data sorts last and ties are stable.
- Preserve existing theme radius, model-name copy, group pricing and permissions.

## Acceptance Criteria

- [ ] Hosted regressions cover incomplete card rows, exactly five slots with zero/one/five/many/invalid observations, detail access and success sorting across pages.
- [ ] Existing performance and billing semantics remain unchanged. No fabricated success values.
- [ ] CI frontend format/type/lint/tests/build pass; all validation is hosted.

## Notes

- User requested immediate correction on 2026-12-03. E: only, no local executable checks, worktrees, backups or deletion.
